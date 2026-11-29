/*
 * rftrace: a macOS stand-in for the `strace -P <path> -e trace=openat,close
 * [-e inject=...]` runs used by RescFlow's evaluation scripts.
 *
 * Loaded with DYLD_INSERT_LIBRARIES; interposes (via the __DATA,__interpose
 * section) the libSystem entry points that Go and Rust binaries import:
 *   open, open$NOCANCEL, openat, openat$NOCANCEL,
 *   close, close$NOCANCEL, write, write$NOCANCEL.
 * Go on darwin calls libSystem through dynamic imports (`nm -u` shows _open,
 * _close, _write), Rust's std and rescflow_rt::close call open/close from libc,
 * so every open/close of the traced path made by the program goes through here.
 *
 * Configuration (environment):
 *   RFTRACE_PATH    trace only open/openat calls whose path argument is exactly
 *                   this string (strace -P compares the string the same way),
 *                   and close calls on the fds those opens returned.
 *   RFTRACE_OUT     log file (opened O_APPEND; one write(2) per event, so lines
 *                   from different threads never interleave and nothing is
 *                   buffered). Without it, nothing is logged.
 *   RFTRACE_INJECT  "<call>:<n>:<errno>", same spec the scripts give strace:
 *                     open:<n>:<E>   (alias openat) the n-th open/openat of
 *                                    RFTRACE_PATH fails with errno E,
 *                     close:<n>:<E>  the n-th close of a traced fd fails.
 *                   <errno> is a name (EMFILE, EIO, ENOENT, EACCES, ...) or a
 *                   number. As with strace's inject=...:error=E, the real
 *                   syscall is NOT executed: an injected open opens nothing; an
 *                   injected close leaves the fd open (and still traced).
 *                   n is assigned when the call enters (log lines are written in
 *                   completion order, so with racing threads the injected line
 *                   need not be the n-th line).
 *                   Counting is per process over all threads (strace counts
 *                   per thread; the scripts only accept strace runs in which all
 *                   traced calls came from one thread, so the two agree).
 *   RFTRACE_STDOUT  if "1", also log write(2) calls on fd 1 (the data), so a
 *                   trace can interleave program output with open/close
 *                   (strace -e trace=openat,close,write).
 *
 * Log format: one line per event, 9 TAB-separated fields:
 *   pid  tid  call  fd  str  ret  errno  errname  injected
 *   call     open | openat | close | write (the $NOCANCEL variants are logged
 *            under the base name, with "_nocancel" appended)
 *   fd       dirfd for openat (AT_FDCWD is -2 on darwin),
 *            -1 for open, the fd for close/write
 *   str      path for open/openat, data for write, "-" for close; escaped:
 *            \\ \t \n \r and \xHH for other non-printable bytes
 *   ret      return value; errno/errname are 0/"-" on success
 *   injected 1 if the result was injected, else 0
 */
#include <errno.h>
#include <fcntl.h>
#include <pthread.h>
#include <stdarg.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

/* The $NOCANCEL variants, under their real symbol names. */
extern int open_nocancel(const char *, int, ...) __asm("_open$NOCANCEL");
extern int openat_nocancel(int, const char *, int, ...) __asm("_openat$NOCANCEL");
extern int close_nocancel(int) __asm("_close$NOCANCEL");
extern ssize_t write_nocancel(int, const void *, size_t) __asm("_write$NOCANCEL");

#define MAX_FD 65536

static pthread_mutex_t mu = PTHREAD_MUTEX_INITIALIZER;
/* Set by the constructor. libSystem's own initializers call close() before
   malloc/getenv are usable (and before our constructor), so until then every
   call is passed through untouched; the program's code runs later. */
static volatile int ready;
static char path_buf[4096];
static const char *trace_path;          /* RFTRACE_PATH, or NULL */
static int log_fd = -1;                 /* RFTRACE_OUT */
static int log_stdout;                  /* RFTRACE_STDOUT=1 */
static int inj_call;                    /* 0 none, 1 open, 2 close */
static long inj_nth;
static int inj_errno;
static long n_opens, n_closes;          /* matched calls so far (under mu) */
static unsigned char tracked[MAX_FD];   /* fds returned by traced opens (under mu) */
static char line[16384];                /* event buffer (under mu) */

static const struct { const char *name; int val; } errnames[] = {
    {"EPERM", EPERM}, {"ENOENT", ENOENT}, {"EINTR", EINTR}, {"EIO", EIO},
    {"ENXIO", ENXIO}, {"EBADF", EBADF}, {"ENOMEM", ENOMEM}, {"EACCES", EACCES},
    {"EFAULT", EFAULT}, {"EBUSY", EBUSY}, {"EEXIST", EEXIST}, {"ENOTDIR", ENOTDIR},
    {"EISDIR", EISDIR}, {"EINVAL", EINVAL}, {"ENFILE", ENFILE}, {"EMFILE", EMFILE},
    {"ENOSPC", ENOSPC}, {"EROFS", EROFS}, {"EAGAIN", EAGAIN}, {"ELOOP", ELOOP},
    {"ENAMETOOLONG", ENAMETOOLONG}, {"EDQUOT", EDQUOT}, {"ETIMEDOUT", ETIMEDOUT},
};

static const char *errname(int e) {
    for (size_t i = 0; i < sizeof errnames / sizeof errnames[0]; i++)
        if (errnames[i].val == e) return errnames[i].name;
    return "E?";
}

static void init(void) {
    int saved = errno;
    const char *p = getenv("RFTRACE_PATH");
    if (p && *p && strlen(p) < sizeof path_buf) { strcpy(path_buf, p); trace_path = path_buf; }
    const char *out = getenv("RFTRACE_OUT");
    if (out && *out) {
        int fd = open(out, O_WRONLY | O_CREAT | O_APPEND | O_CLOEXEC, 0644); /* real open: own image is not interposed */
        if (fd >= 0) {
            /* keep the log fd out of the low range the program uses, so fd numbers match an untraced run */
            int hi = fcntl(fd, F_DUPFD_CLOEXEC, 512);
            if (hi >= 0) { close(fd); fd = hi; }
            log_fd = fd;
        }
    }
    const char *s = getenv("RFTRACE_STDOUT");
    log_stdout = s && strcmp(s, "1") == 0;
    const char *inj = getenv("RFTRACE_INJECT");
    if (inj && *inj) {
        char call[16] = {0}, en[32] = {0};
        long nth = 0;
        if (sscanf(inj, "%15[^:]:%ld:%31s", call, &nth, en) == 3 && nth > 0) {
            int e = 0;
            for (size_t i = 0; i < sizeof errnames / sizeof errnames[0]; i++)
                if (strcmp(errnames[i].name, en) == 0) e = errnames[i].val;
            if (!e) e = atoi(en);
            if (e > 0) {
                if (!strcmp(call, "open") || !strcmp(call, "openat")) inj_call = 1;
                else if (!strcmp(call, "close")) inj_call = 2;
                inj_nth = nth;
                inj_errno = e;
            }
        }
        if (!inj_call) {
            static const char msg[] = "rftrace: bad RFTRACE_INJECT (want call:n:ERRNO)\n";
            write(2, msg, sizeof msg - 1);
        }
    }
    errno = saved;
}

__attribute__((constructor)) static void rftrace_ctor(void) {
    init();
    __atomic_store_n(&ready, 1, __ATOMIC_RELEASE);
}

static int is_ready(void) { return __atomic_load_n(&ready, __ATOMIC_ACQUIRE); }

static size_t esc(char *dst, size_t cap, const char *src, size_t n) {
    static const char hex[] = "0123456789abcdef";
    size_t o = 0;
    for (size_t i = 0; i < n && o + 4 < cap; i++) {
        unsigned char c = (unsigned char)src[i];
        if (c == '\\') { dst[o++] = '\\'; dst[o++] = '\\'; }
        else if (c == '\t') { dst[o++] = '\\'; dst[o++] = 't'; }
        else if (c == '\n') { dst[o++] = '\\'; dst[o++] = 'n'; }
        else if (c == '\r') { dst[o++] = '\\'; dst[o++] = 'r'; }
        else if (c < 0x20 || c >= 0x7f) { dst[o++] = '\\'; dst[o++] = 'x'; dst[o++] = hex[c >> 4]; dst[o++] = hex[c & 15]; }
        else dst[o++] = (char)c;
    }
    return o;
}

/* Caller holds mu. errno of the traced call is passed explicitly; errno is preserved. */
static void emit(const char *call, long fd, const char *str, size_t n, long ret, int err, int injected) {
    if (log_fd < 0) return;
    int saved = errno;
    uint64_t tid = 0;
    pthread_threadid_np(NULL, &tid);
    int o = snprintf(line, sizeof line, "%d\t%llu\t%s\t%ld\t", (int)getpid(), (unsigned long long)tid, call, fd);
    if (str) o += (int)esc(line + o, sizeof line - 200 - o, str, n);
    else line[o++] = '-';
    o += snprintf(line + o, sizeof line - o, "\t%ld\t%d\t%s\t%d\n", ret, ret < 0 ? err : 0, ret < 0 ? errname(err) : "-", injected);
    write(log_fd, line, (size_t)o);
    errno = saved;
}

static int path_matches(const char *path) {
    return trace_path && path && strcmp(path, trace_path) == 0;
}

/* open family: kind 0 open, 1 openat; nocancel selects the $NOCANCEL entry point */
static int do_open(int kind, int nocancel, int dirfd, const char *path, int flags, int mode) {
    if (!is_ready() || !path_matches(path)) {
        if (kind == 0) return nocancel ? open_nocancel(path, flags, mode) : open(path, flags, mode);
        return nocancel ? openat_nocancel(dirfd, path, flags, mode) : openat(dirfd, path, flags, mode);
    }
    pthread_mutex_lock(&mu);
    long k = ++n_opens;
    int injected = inj_call == 1 && k == inj_nth;
    pthread_mutex_unlock(&mu);
    int ret, err = 0;
    if (injected) {
        ret = -1;
        err = inj_errno;
    } else {
        /* The real call runs without the lock: it may block (FIFOs). */
        if (kind == 0) ret = nocancel ? open_nocancel(path, flags, mode) : open(path, flags, mode);
        else ret = nocancel ? openat_nocancel(dirfd, path, flags, mode) : openat(dirfd, path, flags, mode);
        err = errno;
    }
    pthread_mutex_lock(&mu);
    if (ret >= 0 && ret < MAX_FD) tracked[ret] = 1;
    const char *name = kind == 0 ? (nocancel ? "open_nocancel" : "open") : (nocancel ? "openat_nocancel" : "openat");
    emit(name, kind == 0 ? -1 : dirfd, path, strlen(path), ret, err, injected);
    pthread_mutex_unlock(&mu);
    errno = err;
    return ret;
}

static int do_close(int nocancel, int fd) {
    int is_tracked = 0;
    if (is_ready() && fd >= 0 && fd < MAX_FD) {
        pthread_mutex_lock(&mu);
        is_tracked = tracked[fd];
        long k = is_tracked ? ++n_closes : 0;
        int injected = is_tracked && inj_call == 2 && k == inj_nth;
        if (is_tracked) {
            int ret, err = 0;
            if (injected) {
                /* strace inject skips the syscall: the fd stays open and traced. */
                ret = -1;
                err = inj_errno;
            } else {
                /* Hold the lock across close so a concurrent open cannot reuse the fd
                   number and be marked untracked by us afterwards. close(2) on a
                   regular file does not block indefinitely. */
                ret = nocancel ? close_nocancel(fd) : close(fd);
                err = errno;
                tracked[fd] = 0; /* on darwin the fd is released even if close fails (except EBADF) */
            }
            emit(nocancel ? "close_nocancel" : "close", fd, NULL, 0, ret, err, injected);
            pthread_mutex_unlock(&mu);
            errno = err;
            return ret;
        }
        pthread_mutex_unlock(&mu);
    }
    return nocancel ? close_nocancel(fd) : close(fd);
}

static ssize_t do_write(int nocancel, int fd, const void *buf, size_t n) {
    ssize_t ret = nocancel ? write_nocancel(fd, buf, n) : write(fd, buf, n);
    if (fd == 1 && is_ready() && log_stdout && log_fd >= 0) {
        int err = errno;
        pthread_mutex_lock(&mu);
        size_t shown = ret > 0 ? (size_t)ret : 0;
        if (shown > 4000) shown = 4000;
        emit(nocancel ? "write_nocancel" : "write", fd, buf, shown, (long)ret, err, 0);
        pthread_mutex_unlock(&mu);
        errno = err;
    }
    return ret;
}

static int rf_open(const char *path, int flags, ...) {
    int mode = 0;
    if (flags & O_CREAT) { va_list ap; va_start(ap, flags); mode = va_arg(ap, int); va_end(ap); }
    return do_open(0, 0, -1, path, flags, mode);
}
static int rf_open_nocancel(const char *path, int flags, ...) {
    int mode = 0;
    if (flags & O_CREAT) { va_list ap; va_start(ap, flags); mode = va_arg(ap, int); va_end(ap); }
    return do_open(0, 1, -1, path, flags, mode);
}
static int rf_openat(int dirfd, const char *path, int flags, ...) {
    int mode = 0;
    if (flags & O_CREAT) { va_list ap; va_start(ap, flags); mode = va_arg(ap, int); va_end(ap); }
    return do_open(1, 0, dirfd, path, flags, mode);
}
static int rf_openat_nocancel(int dirfd, const char *path, int flags, ...) {
    int mode = 0;
    if (flags & O_CREAT) { va_list ap; va_start(ap, flags); mode = va_arg(ap, int); va_end(ap); }
    return do_open(1, 1, dirfd, path, flags, mode);
}
static int rf_close(int fd) { return do_close(0, fd); }
static int rf_close_nocancel(int fd) { return do_close(1, fd); }
static ssize_t rf_write(int fd, const void *b, size_t n) { return do_write(0, fd, b, n); }
static ssize_t rf_write_nocancel(int fd, const void *b, size_t n) { return do_write(1, fd, b, n); }

#define INTERPOSE(repl, orig) \
    __attribute__((used)) static const struct { const void *r; const void *o; } \
    interpose_##repl __attribute__((section("__DATA,__interpose"))) = {(const void *)(uintptr_t)&repl, (const void *)(uintptr_t)&orig}

INTERPOSE(rf_open, open);
INTERPOSE(rf_open_nocancel, open_nocancel);
INTERPOSE(rf_openat, openat);
INTERPOSE(rf_openat_nocancel, openat_nocancel);
INTERPOSE(rf_close, close);
INTERPOSE(rf_close_nocancel, close_nocancel);
INTERPOSE(rf_write, write);
INTERPOSE(rf_write_nocancel, write_nocancel);
