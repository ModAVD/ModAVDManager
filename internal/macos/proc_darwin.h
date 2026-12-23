#pragma once

#include <errno.h>
#include <libproc.h>
#include <sys/proc.h>
#include <unistd.h>

static inline int bsd_info(int pid, struct proc_bsdinfo *info) {
    errno = 0;
    int n = proc_pidinfo(pid, PROC_PIDTBSDINFO, 0, info, sizeof(*info));
    return n == sizeof(*info) ? 0 : (errno ? errno : EIO);
}

static inline uint64_t process_birth(const struct proc_bsdinfo *info) {
    return info->pbi_start_tvsec * 1000000ULL + info->pbi_start_tvusec;
}

static inline uint64_t owned_birth(pid_t pid) {
    struct proc_bsdinfo info = {0};
    if (pid <= 0 || bsd_info(pid, &info) || info.pbi_pid != (uint32_t)pid ||
        info.pbi_uid != geteuid() || info.pbi_status == SZOMB) return 0;
    return process_birth(&info);
}
