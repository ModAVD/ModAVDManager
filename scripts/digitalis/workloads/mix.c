// Same code and inputs on both Android ABIs. No file or graphics I/O in timed sections.
#include <fnmatch.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <zlib.h>

static void require(int ok) {
    if (!ok) exit(2);
}
static unsigned long now(void) {
    struct timespec t;
    require(clock_gettime(CLOCK_MONOTONIC, &t) == 0);
    return (unsigned long)t.tv_sec * 1000000000UL + t.tv_nsec;
}
static unsigned check(const void *data, size_t n) {
    return (unsigned)adler32(1, data, n);
}
static uint32_t seed;
static uint32_t next(void) {
    seed = seed * 1664525u + 1013904223u;
    return seed;
}

// An asset index with repeated prefixes, varied file IDs and three file types.
enum { FILES = 8192, STRIDE = 32, INFLATES = 4 };
static char names[FILES][STRIDE];
static unsigned char matches[FILES], expected[FILES];
static unsigned char packed[sizeof names * 2], decoded[INFLATES][sizeof names];
static void assets(void) {
    static const char *const ext[] = {"png", "ogg", "bin"};
    for (unsigned i = 0; i < FILES; i++) {
        unsigned zone = next() >> 28, id = next() % 1000000, type = (next() >> 8) % 3;
        int len = snprintf(names[i], STRIDE, "assets/map%02u/tex_%06u.%s", zone, id, ext[type]);
        require(len > 0 && len < STRIDE);
        expected[i] = (zone >= 3 && zone <= 9 && type == 0) | ((type == 1 && id >= 500000) << 1);
    }
}
static void select_files(void) {
    for (unsigned i = 0; i < FILES; i++) {
        int image = !fnmatch("assets/map0[3-9]/tex_*.png", names[i], FNM_PATHNAME);
        int sound = !fnmatch("assets/*/tex_[5-9]?????.ogg", names[i], FNM_PATHNAME);
        matches[i] = image | (sound << 1);
    }
}

// Decode a packed field of unsigned protobuf varints with mixed widths.
enum { VALUES = 524288 };
static uint32_t source[VALUES], result[VALUES];
static unsigned char encoded[VALUES * 5];
static size_t encode(void) {
    size_t n = 0;
    for (unsigned i = 0; i < VALUES; i++) {
        unsigned shift = (next() >> 24) % 28;
        uint32_t v = source[i] = next() >> shift;
        while (v >= 128) {
            encoded[n++] = (unsigned char)(v | 128);
            v >>= 7;
        }
        encoded[n++] = (unsigned char)v;
    }
    return n;
}
static size_t decode(void) {
    size_t n = 0;
    for (unsigned i = 0; i < VALUES; i++) {
        uint32_t v = 0;
        for (unsigned shift = 0; shift <= 28; shift += 7) {
            unsigned byte = encoded[n++];
            v |= (byte & 127u) << shift;
            if (byte < 128) break;
        }
        result[i] = v;
    }
    return n;
}

// Shortest distances from a spawn tile on a four-connected map. Closed border.
enum { SIDE = 512, CELLS = SIDE * SIDE, SPAWN = SIDE + 1 };
static int dist[CELLS], queue[CELLS];
static const int step[] = {-1, 1, -SIDE, SIDE};
static void terrain(void) {
    for (int i = 0; i < CELLS; i++) {
        int row = i / SIDE, col = i % SIDE;
        int blocked = !row || !col || row == SIDE-1 || col == SIDE-1;
        if (row > 1 && col > 1 && (next() >> 24) < 48) blocked = 1;
        dist[i] = blocked ? -2 : -1;
    }
    dist[SPAWN] = 0;
}
static void traverse(void) {
    queue[0] = SPAWN;
    for (int head = 0, tail = 1; head < tail; head++) {
        int pos = queue[head];
        for (int k = 0; k < 4; k++) {
            int p = pos + step[k];
            if (dist[p] == -1) {
                dist[p] = dist[pos] + 1;
                queue[tail++] = p;
            }
        }
    }
}
static void check_distances(void) {
    require(dist[SPAWN] == 0);
    for (int i = 0; i < CELLS; i++) {
        if (dist[i] == -2 || i == SPAWN) continue;
        int shortest = -1;
        for (int k = 0; k < 4; k++) {
            int d = dist[i + step[k]];
            if (d >= 0 && (shortest == -1 || d + 1 < shortest)) shortest = d + 1;
        }
        require(dist[i] == shortest);
    }
}

#ifdef __x86_64__
__attribute__((force_align_arg_pointer))
#endif
void _start(void) {
    for (unsigned t = 0; t < 10; t++) {
        seed = 71 + t;
        assets();
        unsigned long n = sizeof packed;
        unsigned long start = now();
        int status = compress2(packed, &n, (const Bytef *)names, sizeof names, 6);
        unsigned long deflate_ns = now() - start;
        require(status == Z_OK && n > 0);
        start = now();
        for (int k = 0; k < INFLATES; k++) {
            unsigned long size = sizeof names;
            require(uncompress(decoded[k], &size, packed, n) == Z_OK && size == sizeof names);
        }
        unsigned long inflate_ns = now() - start;
        for (int k = 0; k < INFLATES; k++) require(!memcmp(names, decoded[k], sizeof names));
        start = now();
        select_files();
        unsigned long glob_ns = now() - start;
        require(!memcmp(matches, expected, sizeof matches));
        size_t bytes = encode();
        start = now();
        size_t used = decode();
        unsigned long varint_ns = now() - start;
        require(used == bytes && !memcmp(source, result, sizeof source));
        terrain();
        start = now();
        traverse();
        unsigned long bfs_ns = now() - start;
        check_distances();
        printf("trial %u %lu %lu %lu %lu %lu %u %u %u %u %u\n", t,
               deflate_ns, inflate_ns, glob_ns, varint_ns, bfs_ns,
               check(packed, n), check(decoded, sizeof decoded), check(matches, sizeof matches),
               check(result, sizeof result), check(dist, sizeof dist));
    }
    exit(0);
}
