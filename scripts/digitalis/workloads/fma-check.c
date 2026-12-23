// AArch64 FMADD/FMLA differential check. Stdout is a stream of raw records.
// Use integer bit patterns throughout, including for signalling NaNs.
typedef unsigned u32;
typedef unsigned long u64;
typedef struct { u32 n[4], m[4], a[4]; } Input;
typedef struct { u32 q[4], fpsr; } Record;
_Static_assert(sizeof(Input) == 48 && sizeof(Record) == 20, "Unexpected AArch64 layout");
#define COUNT(a) (sizeof(a) / sizeof((a)[0]))

// Name, destination, active lanes, broadcast lane (4 = none), instruction.
// The last two forms overwrite an input, including the broadcast register.
#define OPS(X) \
  X(add,    2, 1, 4, "fmadd s2, s0, s1, s2")        \
  X(sub,    2, 1, 4, "fmsub s2, s0, s1, s2")        \
  X(nadd,   2, 1, 4, "fnmadd s2, s0, s1, s2")       \
  X(nsub,   2, 1, 4, "fnmsub s2, s0, s1, s2")       \
  X(ia,     2, 1, 2, "fmla s2, s0, v1.s[2]")        \
  X(is,     2, 1, 0, "fmls s2, s0, v1.s[0]")        \
  X(a2,     2, 2, 4, "fmla v2.2s, v0.2s, v1.2s")    \
  X(s2,     2, 2, 4, "fmls v2.2s, v0.2s, v1.2s")    \
  X(a4,     2, 4, 4, "fmla v2.4s, v0.4s, v1.4s")    \
  X(s4,     2, 4, 4, "fmls v2.4s, v0.4s, v1.4s")    \
  X(ia4,    2, 4, 0, "fmla v2.4s, v0.4s, v1.s[0]")  \
  X(is4,    2, 4, 2, "fmls v2.4s, v0.4s, v1.s[2]")  \
  X(ia2,    2, 2, 3, "fmla v2.2s, v0.2s, v1.s[3]")  \
  X(is2,    2, 2, 1, "fmls v2.2s, v0.2s, v1.s[1]")  \
  X(aliasm, 1, 4, 0, "fmla v1.4s, v0.4s, v1.s[0]")  \
  X(aliasn, 0, 4, 1, "fmls v0.4s, v0.4s, v1.s[1]")

// Keep each opcode at its own entry point so the translator can cache it
// before the FPCR/FPSR writes, which may themselves enter the interpreter.
#define KERNEL(name, dst, lanes, index, insn)                                     \
  __attribute__((noinline)) static void op_##name(const Input *in, Record *out) { \
    asm volatile("ldp q0, q1, [%0]\n ldr q2, [%0,#32]\n" insn "\n str q" #dst     \
                 ", [%1]" :: "r"(in), "r"(out) : "v0", "v1", "v2", "memory");     \
  }
OPS(KERNEL)
#define ENTRY(name, dst, lanes, index, insn) {op_##name, lanes, index},
static const struct {
  void (*run)(const Input *, Record *);
  unsigned lanes, index;
} ops[] = {OPS(ENTRY)};

// Exact cancellation, double rounding, gradual underflow, flush before
// rounding, overflow, sign of zero, infinities and NaN payload priority.
static const u32 edge[][3] = {
  {0x3f800000, 0x3f800000, 0xbf800000}, {0x80000000, 0x3f800000, 0x80000000},
  {0x3f800800, 0x3f800800, 0x1c800000}, {0x3f800800, 0x3f800800, 0x9c800000},
  {0x1a000080, 0x19ffff00, 0x00400001}, {0x00800000, 0x00800000, 1},
  {0x00800000, 0x3f000000, 0},          {0x80800000, 0x00800000, 0x00800000},
  {0x80800000, 0x34000001, 0x00800001}, {0x80800000, 0x34000000, 0x00800001},
  {0x007fffff, 0x3f800000, 1},          {0x80000001, 0x3f800000, 0},
  {0x7f7fffff, 0x40000000, 0},          {0xff7fffff, 0x40000000, 0},
  {0x7f800000, 1, 0},                   {0x7f800000, 0x3f800000, 0xff800000},
  {0x7f800000, 0, 0x7fc00011},          {0x7f800000, 1, 0xffc000aa},
  {0x7f800000, 1, 0xff801234},          {0x7f800123, 0x80000001, 0x7fc00456},
  {0x7fc00011, 0xffc000aa, 0x7fc00456}, {0x7fc00011, 0xff801234, 0x7f800123},
};

static u32 next(u32 *state) { return *state = *state * 1664525u + 1013904223u; }

static u32 sample(Input *in, unsigned i, unsigned op, u32 *seed) {
  if (i < COUNT(edge) * 4) {
    // Rotate one difficult lane among exact finite lanes. This includes
    // inactive lanes, whose signalling NaNs must not affect FPSR.
    for (unsigned j = 0; j < 4; ++j) {
      in->n[j] = 0x3f800000 + (j << 23);
      in->m[j] = 0x40000000 + (j << 23);
      in->a[j] = 0xbf800000 + (j << 23);
    }
    unsigned lane = i % 4, index = ops[op].index;
    in->n[lane] = edge[i / 4][0];
    if (index == 4) in->m[lane] = edge[i / 4][1];
    else if (lane < ops[op].lanes) in->m[index] = edge[i / 4][1];
    in->a[lane] = edge[i / 4][2];
    return 1u << 27;  // Sticky QC.
  }
  for (unsigned j = 0; j < 4; ++j) {
    in->n[j] = next(seed);
    in->m[j] = next(seed);
    in->a[j] = next(seed);
  }
  return next(seed) & 0x0800009fu;  // QC, IDC and sticky arithmetic exceptions.
}

static long syscall3(long nr, long fd, const void *buf, long bytes) {
  register long x0 asm("x0") = fd;
  register const void *x1 asm("x1") = buf;
  register long x2 asm("x2") = bytes;
  register long x8 asm("x8") = nr;
  asm volatile("svc 0" : "+r"(x0) : "r"(x1), "r"(x2), "r"(x8) : "cc", "memory");
  return x0;
}

static Record output[256];
static int check(void) {
  Input in;
  u32 warmup_seed = 333;
  sample(&in, 0, 0, &warmup_seed);
  for (unsigned op = 0; op < COUNT(ops); ++op) ops[op].run(&in, output);
  int bad = 0;
  for (u64 mode = 0; mode < 16; ++mode) {  // RMode, FZ, DN.
    for (unsigned op = 0; op < COUNT(ops); ++op) {
      u32 seed = 333;
      for (unsigned i = 0; i < COUNT(output); ++i) {
        u64 sticky = sample(&in, i, op, &seed);
        asm volatile("msr fpcr, %0\n msr fpsr, %1" :: "r"(mode << 22), "r"(sticky) : "memory");
        ops[op].run(&in, &output[i]);
        u64 fpsr;
        asm volatile("mrs %0, fpsr" : "=r"(fpsr) :: "memory");
        output[i].fpsr = (u32)fpsr;
        bad |= (fpsr & sticky) != sticky;
        for (unsigned j = ops[op].lanes; j < 4; ++j) bad |= output[i].q[j] != 0;
      }
      long written = 0;
      while (written < (long)sizeof(output)) {
        long n = syscall3(64, 1, (char *)output + written, sizeof(output) - written);
        if (n == -4) continue;  // EINTR
        if (n <= 0) return 2;
        written += n;
      }
    }
  }
  return bad;
}

void _start(void) {
  syscall3(93, check(), (const void *)0, 0);
  __builtin_unreachable();
}
