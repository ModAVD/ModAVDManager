#pragma once

#include <limits.h>
#include <stdint.h>

#define MV_CLI_IDENTIFIER "org.modavd.cli"
#define MV_MANAGER_CLI_IDENTIFIER "org.modavd.manager-cli"
#define MV_MANAGER_IDENTIFIER "org.modavd.manager"
#define MV_DISPLAY_IDENTIFIER "org.modavd.NextDisplay.lab"

int mv_temporary_root(char *);
int mv_display_valid(const char *, const char *, const char *);
int mv_extras_valid(const char *, const char *, const char *);
int mv_display_launch(const char *, const char *, const char *, int, int, uint64_t *, void **);
void mv_display_finish(void *, uint64_t, int);
int mv_display_peer(int, int, uint64_t, unsigned int, const char *, unsigned char *, int);
