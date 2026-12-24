// Single-process, no-libc Linux workloads for a native host and AArch64 translation.
// Uses Linux 64-bit syscalls only. exit_group also terminates optimizer workers.
#include <stdint.h>

#if defined(__aarch64__)
enum { WRITE = 64, CLOCK = 113, EXIT_GROUP = 94 };
static long call(long nr, long a, long b, long c) {
    register long x8 __asm__("x8") = nr, x0 __asm__("x0") = a;
    register long x1 __asm__("x1") = b, x2 __asm__("x2") = c;
    __asm__ volatile ("svc 0" : "+r"(x0) : "r"(x1), "r"(x2), "r"(x8) : "cc", "memory");
    return x0;
}
#elif defined(__x86_64__)
enum { WRITE = 1, CLOCK = 228, EXIT_GROUP = 231 };
static long call(long nr, long a, long b, long c) {
    long ret;
    __asm__ volatile ("syscall" : "=a"(ret) : "a"(nr), "D"(a), "S"(b), "d"(c)
                      : "rcx", "r11", "cc", "memory");
    return ret;
}
#else
#error Requires AArch64 or x86-64
#endif

static __attribute__((noreturn)) void finish(long code) {
    call(EXIT_GROUP, code, 0, 0);
    __builtin_unreachable();
}

static uint64_t now(void) {
    struct { long sec, nsec; } ts;
    if (call(CLOCK, 1, (long)&ts, 0)) finish(2);
    return (uint64_t)ts.sec * 1000000000 + ts.nsec;
}

static void emit(const uint64_t *values, unsigned length) {
    char line[320], digits[20];
    unsigned pos = 0;
    for (unsigned i = 0; i < length; i++) {
        uint64_t n = values[i];
        unsigned len = 0;
        do {
            digits[len++] = '0' + n % 10;
            n /= 10;
        } while (n);
        while (len) line[pos++] = digits[--len];
        line[pos++] = i + 1 == length ? '\n' : ' ';
    }
    if (call(WRITE, 1, (long)line, pos) != pos) finish(3);
}

enum { N = 128*128, TILES = 64 };
static uint32_t src[N], coordinates[N], dst[N];

static inline __attribute__((always_inline)) unsigned unorm10(unsigned mantissa,unsigned q) {
    // RGB9E5: mantissa * 2^(exponent - 24). Preserve one rounding bit
    // before clamping to 10-bit UNORM.
    unsigned scaled = (((mantissa*2046u) >> q) + 1u) >> 1;
    return scaled < 1023 ? scaled : 1023;
}

static __attribute__((noinline)) void hdr(void) {
    for(unsigned i=0; i<N; i++) {
        unsigned p=src[i], e=p>>27;
        unsigned q=24-(e < 24 ? e : 24);
        unsigned r=unorm10(p&511,q), g=unorm10((p>>9)&511,q), b=unorm10((p>>18)&511,q);
        dst[i]=r | (g<<10) | (b<<20) | 0xc0000000u;
    }
}

static __attribute__((noinline)) void alpha(void) {
    // Nearest sampling from 8x8 4-bit alpha tiles. Rows have been fetched
    // by the texture walker. Select the nibble and apply coverage to luma.
    for(unsigned i=0; i<N; i++) {
        unsigned coord=coordinates[i], row=src[i];
        unsigned opacity=(row >> ((coord&7)*4))&15;
        unsigned luma=(coord>>8)&255;
        dst[i]=(luma*opacity + 7)/15;
    }
}

static __attribute__((noinline)) void rgb565(void) {
    // Expand RGB565 to 8 bits per channel by replicating the high bits.
    for(unsigned i=0; i<N; i++) {
        unsigned p=src[i], r=(p>>11)&31, g=(p>>5)&63, b=p&31;
        unsigned red=(r<<3)|(r>>2), green=(g<<2)|(g>>4), blue=(b<<3)|(b>>2);
        dst[i]=0xff000000u | (red<<16) | (green<<8) | blue;
    }
}

static volatile uint32_t integer_result;
static void integer_loop(uint32_t v) {
    for (unsigned i = 0; i < 2000000; ++i) {
        v += v << 5;
        v ^= v >> 9;
        v += i;
    }
    integer_result = v;
}

enum { POINTS = 4096 };
static float x[POINTS], y[POINTS], z[POINTS], out[POINTS];

// Same attenuation calculation with and without explicit fused rounding.
// Inlining specializes both versions so the inner loop has no mode dispatch.
static inline __attribute__((always_inline)) void lights(unsigned seed, int fused) {
    for (unsigned k = 0; k < 256; ++k) {
        float center = (k + seed) / 256.0f;
        for (unsigned i = 0; i < POINTS; ++i) {
            float dx = x[i] - center, dy = y[i] + center, dz = z[i] - 0.5f;
            float d2 = fused ? __builtin_fmaf(dz, dz, __builtin_fmaf(dy, dy, dx*dx))
                             : dx*dx + dy*dy + dz*dz;
            float value = fused ? __builtin_fmaf(0.1f, out[i], 1.0f) : 1.0f + 0.1f*out[i];
            out[i] = value / (1.0f + d2);
        }
    }
}

static __attribute__((noinline)) void fp32_loop(unsigned seed) { lights(seed, 0); }
static __attribute__((noinline)) void fma_loop(unsigned seed) { lights(seed, 1); }

static uint32_t checksum(void) {
    uint32_t hash = 0;
    for (unsigned i = 0; i < POINTS; ++i) {
        uint32_t bits;
        __builtin_memcpy(&bits, &out[i], sizeof(bits));
        hash = hash * 33 + bits;
        out[i] = 0;
    }
    return hash;
}

// Do not time input generation or result checks. Reuse the same tile in a
// batch, but do not let the compiler discard any individual kernel call.
static void draw(void (*kernel)(void), uint64_t *ns, uint64_t *sum) {
    uint64_t begin = now();
    for (unsigned t = 0; t < TILES; t++) {
        __asm__ volatile ("" ::: "memory");
        kernel();
    }
    *ns = now() - begin;
    uint32_t hash = 0;
    for (unsigned i = 0; i < N; i++) hash = hash * 33 + dst[i];
    *sum = hash;
}

#ifdef __x86_64__
__attribute__((force_align_arg_pointer))
#endif
void _start(void) {
    for (unsigned i = 0; i < POINTS; ++i) {
        x[i] = (i % 251) / 256.0f;
        y[i] = (i % 257) / 256.0f;
        z[i] = (i % 47) / 64.0f;
    }
    for (unsigned trial = 0; trial < 30; trial++) {
        unsigned seed = trial % 10;
        for (unsigned i = 0; i < N; i++) {
            unsigned u = i % 128, v = i / 128;
            unsigned r = (u*3+v+seed)&511, g = (v*4+seed*7)&511, b = (u*v+seed)&511;
            unsigned e = 10 + ((u*5+v*3+seed)%17);
            src[i] = r | (g<<9) | (b<<18) | (e<<27);
            coordinates[i] = ((u*13+seed+v*v)>>2)&7;
            coordinates[i] |= ((u+3*v+seed)&255)<<8;
        }
        uint64_t row[13];
        row[0] = trial;
        draw(hdr, &row[1], &row[7]);
        draw(alpha, &row[2], &row[8]);
        draw(rgb565, &row[3], &row[9]);
        uint64_t start = now();
        fp32_loop(seed);
        row[4] = now() - start;
        row[10] = checksum();
        start = now();
        fma_loop(seed);
        row[5] = now() - start;
        row[11] = checksum();
        start = now();
        integer_loop(17 + seed);
        row[6] = now() - start;
        row[12] = integer_result;
        emit(row, 13);
    }
    finish(0);
}
