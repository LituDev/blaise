#ifndef BZ_FREESTANDING
// copy_out copies s to where there is room for cap bytes, and gives its length; or
// too_long, by the number that the contract has for it.
inline int copy_out(std::string_view s, unsigned char* to, std::size_t cap, int too_long = -2) {
  if (s.size() > cap) return too_long;
  if (!s.empty()) std::memcpy(to, s.data(), s.size());
  return static_cast<int>(s.size());
}

#ifdef BZ_OS
// ------------------------------------------------------------------ files

// What std.os binds beyond the C library's own functions. A failure is
// the value of errno, or one of the codes below, as the contract names them.
namespace file {

constexpr int end = -1;
constexpr int too_long = -2;
constexpr int failed = -4;

inline long read(std::FILE* f, unsigned char* to, std::size_t cap) {
  const std::size_t got = std::fread(to, 1, cap, f);
  if (got != 0) return static_cast<long>(got);
  return std::ferror(f) != 0 ? failed : end;
}

// read_line reads up to and past the next line ending, which it leaves out.
// A line over cap bytes is skipped whole. The stream is not locked: a File has one
// owner, and who reads from it has it alone.
inline long read_line(std::FILE* f, unsigned char* to, std::size_t cap) {
#ifdef _WIN32
  const auto next = [f] { return ::_fgetc_nolock(f); };
#else
  const auto next = [f] { return getc_unlocked(f); };
#endif
  std::size_t n = 0;
  int last = 0;  // the last byte read, kept or not
  int c = next();
  const bool any = c != EOF;
  for (; c != EOF && c != '\n'; c = next()) {
    if (n < cap) to[n] = static_cast<unsigned char>(c);
    ++n;
    last = c;
  }
  if (std::ferror(f) != 0) return failed;
  if (!any) return end;
  if (n != 0 && last == '\r') --n;
  return n > cap ? too_long : static_cast<long>(n);
}

// status is what a function that gives 0 or sets errno says: 0 or errno.
inline int status(int r) { return r == 0 ? 0 : (errno != 0 ? errno : failed); }

inline int write(std::FILE* f, const unsigned char* from, std::size_t n) {
  return status(n == 0 || std::fwrite(from, 1, n, f) == n ? 0 : -1);
}

inline int seek(std::FILE* f, std::uint64_t at) {
#ifdef _WIN32
  return status(::_fseeki64(f, static_cast<long long>(at), SEEK_SET));
#else
  return status(::fseeko(f, static_cast<off_t>(at), SEEK_SET));
#endif
}

}  // namespace file

namespace args {
inline std::size_t count(const Args& a) { return a.n > 0 ? static_cast<std::size_t>(a.n) - 1 : 0; }
// The argument at i, from 0 for the first after the program's name, copied
// into p[0..cap]; -1 when there is none, -2 when it is longer than cap.
inline std::int64_t get(const Args& a, std::size_t i, std::uint8_t* p, std::size_t cap) {
  if (i >= count(a)) return -1;
  return copy_out(a.v[i + 1], p, cap);
}
}  // namespace args

namespace dir {
using file::status;

inline int make(const char* path) {
#ifdef _WIN32
  return status(::_mkdir(path));
#else
  return status(::mkdir(path, 0777));
#endif
}

inline int remove(const char* path) { return status(::rmdir(path)); }

// kind_of is what the directory itself says of an entry: 1 for a file, 2 for a
// folder, 3 for a link, 4 for a device and the like, and 0 where it does not say.
inline int kind_of([[maybe_unused]] const dirent* e) {
#ifdef _WIN32
  return 0;
#else
  switch (e->d_type) {
    case DT_UNKNOWN: return 0;
    case DT_REG: return 1;
    case DT_DIR: return 2;
    case DT_LNK: return 3;
    default: return 4;
  }
#endif
}

inline int next(DIR* d, unsigned char* to, std::size_t cap, int* kind = nullptr) {
  for (;;) {
    errno = 0;
    const dirent* e = ::readdir(d);  // NOLINT(concurrency-mt-unsafe): d has one owner
    if (e == nullptr) return errno == 0 ? -1 : -4;
    const std::string_view name(e->d_name);
    if (name == "." || name == "..") continue;
    if (kind != nullptr) *kind = kind_of(e);
    return copy_out(name, to, cap);
  }
}

}  // namespace dir

namespace file {

struct Info {
  std::int64_t size;
  std::int64_t modified;
  std::uint32_t mode;
  bool folder;
  bool link;
};

// What each system calls differently, or does not have.
#ifdef _WIN32
using Stat = struct _stat64;
inline int look(const char* path, bool /*follow*/, Stat* s) { return ::_stat64(path, s); }
inline int look(std::FILE* f, Stat* s) { return ::_fstat64(::_fileno(f), s); }
inline Info info_from(const Stat& s) {
  return Info{
      .size = s.st_size,
      .modified = s.st_mtime * 1000,
      .mode = static_cast<std::uint32_t>(s.st_mode) & 0777U,
      .folder = (s.st_mode & _S_IFMT) == _S_IFDIR,
      .link = false,
  };
}
inline int host(unsigned char* to, std::size_t cap) {
  const char* const b = std::getenv("COMPUTERNAME");
  return b == nullptr ? failed : copy_out(b, to, cap);
}
inline int chmod(const char* path, unsigned mode) {
  return status(::_chmod(path, static_cast<int>(mode & 0600U)));
}
inline int symlink(const char* /*to*/, const char* /*path*/) { return failed; }
inline int read_link(const char* /*path*/, unsigned char* /*to*/, std::size_t /*cap*/) {
  return failed;
}
#else
using Stat = struct stat;
inline int look(const char* path, bool follow, Stat* s) {
  return follow ? ::stat(path, s) : ::lstat(path, s);
}
inline int look(std::FILE* f, Stat* s) { return ::fstat(::fileno(f), s); }
inline Info info_from(const Stat& s) {
#ifdef __APPLE__
  const timespec t = s.st_mtimespec;
#else
  const timespec t = s.st_mtim;
#endif
  const auto kind = static_cast<std::uint32_t>(s.st_mode) & static_cast<std::uint32_t>(S_IFMT);
  return Info{
      .size = s.st_size,
      .modified = (static_cast<std::int64_t>(t.tv_sec) * 1000) + (t.tv_nsec / 1000000),
      .mode = static_cast<std::uint32_t>(s.st_mode) & 07777U,
      .folder = kind == static_cast<std::uint32_t>(S_IFDIR),
      .link = kind == static_cast<std::uint32_t>(S_IFLNK),
  };
}
inline int host(unsigned char* to, std::size_t cap) {
  char b[256] = {};
  return ::gethostname(b, sizeof b - 1) != 0 ? failed : copy_out(b, to, cap);
}
inline int chmod(const char* path, unsigned mode) {
  return status(::chmod(path, static_cast<mode_t>(mode)));
}
inline int symlink(const char* to, const char* path) { return status(::symlink(to, path)); }
inline int read_link(const char* path, unsigned char* to, std::size_t cap) {
  char b[4097];
  const auto n = ::readlink(path, b, sizeof b);
  return n < 0 ? failed : copy_out({b, static_cast<std::size_t>(n)}, to, cap);
}
#endif

// told gives the caller what look found, where it did.
inline int told(int looked, const Stat& s, Info* to) {
  if (looked != 0) return status(looked);
  *to = info_from(s);
  return 0;
}

// info gives what the system knows of a file, or of the link itself.
inline int info(const char* path, bool follow, Info* to) {
  Stat s{};
  return told(look(path, follow, &s), s, to);
}

inline int info_of(std::FILE* f, Info* to) {
  Stat s{};
  return told(look(f, &s), s, to);
}

inline int working(unsigned char* to, std::size_t cap) {
  char b[4097];
  return ::getcwd(b, sizeof b) == nullptr ? failed : copy_out(b, to, cap);
}

inline int pid() { return ::getpid(); }

}  // namespace file
#endif

#ifdef BZ_USER
// What std.os.user binds. The codes are the contract's.
namespace user {

constexpr int unknown = -1;

inline int give(const char* s, unsigned char* to, std::size_t cap) {
  return s == nullptr ? unknown : copy_out(s, to, cap);
}

#ifdef _WIN32
inline std::int64_t id() { return unknown; }
inline std::int64_t group() { return unknown; }
inline std::int64_t find(const char* /*name*/) { return unknown; }
inline int name(std::uint32_t /*id*/, unsigned char* to, std::size_t cap) {
  return give(std::getenv("USERNAME"), to, cap);
}
inline int full_name(std::uint32_t id, unsigned char* to, std::size_t cap) {
  return name(id, to, cap);
}
inline int home(std::uint32_t /*id*/, unsigned char* to, std::size_t cap) {
  return give(std::getenv("USERPROFILE"), to, cap);
}
#else
inline std::int64_t id() { return ::getuid(); }
inline std::int64_t group() { return ::getgid(); }

// row calls use with what get, one of the C library's two, knows of a user.
template <class Get, class Key, class F>
auto row(Get get, Key key, F use) {
  std::vector<char> room(16384);
  passwd p{};
  passwd* found = nullptr;
  get(key, &p, room.data(), room.size(), &found);
  return use(found);
}

inline std::int64_t find(const char* name) {
  return row(::getpwnam_r, name, [](const passwd* p) -> std::int64_t {
    return p == nullptr ? unknown : static_cast<std::int64_t>(p->pw_uid);
  });
}
inline int name(std::uint32_t id, unsigned char* to, std::size_t cap) {
  return row(::getpwuid_r, id,
             [&](const passwd* p) { return give(p ? p->pw_name : nullptr, to, cap); });
}
// full_name is what is before the first comma of the comment.
inline int full_name(std::uint32_t id, unsigned char* to, std::size_t cap) {
  return row(::getpwuid_r, id, [&](const passwd* p) {
    if (p == nullptr) return unknown;
    const std::string_view all(p->pw_gecos);
    return copy_out(all.substr(0, all.find(',')), to, cap);
  });
}
inline int home(std::uint32_t id, unsigned char* to, std::size_t cap) {
  return row(::getpwuid_r, id,
             [&](const passwd* p) { return give(p ? p->pw_dir : nullptr, to, cap); });
}
#endif

}  // namespace user
#endif

#ifdef BZ_SIGNAL
// What std.os.signal binds. A handler may do next to nothing, so it only
// notes which signal came, and on Unix writes a byte to a pipe that wait
// looks at.
namespace signals {

constexpr int timeout = -1;
#ifdef _WIN32
constexpr int all[] = {-1, SIGINT, -1, SIGTERM, -1, -1};
#else
constexpr int all[] = {SIGHUP, SIGINT, SIGQUIT, SIGTERM, SIGUSR1, SIGUSR2};
inline int pipe_ends[2] = {-1, -1};
#endif
inline std::atomic<unsigned> came{0};
static_assert(std::atomic<unsigned>::is_always_lock_free);

inline void on(int s) {
  for (unsigned i = 0; i < 6; i++)
    if (all[i] == s) came.fetch_or(1U << i);
#ifdef _WIN32
  std::signal(s, on);
#else
  const int kept = errno;
  const char c = 0;
  if (::write(pipe_ends[1], &c, 1) < 0) {
    // It is full: wait has plenty to look at.
  }
  errno = kept;
#endif
}

inline bool notify() {
#ifdef _WIN32
  return std::signal(SIGINT, on) != SIG_ERR && std::signal(SIGTERM, on) != SIG_ERR;
#else
  if (pipe_ends[0] < 0) {
    if (::pipe(pipe_ends) != 0) return false;
    for (const int fd : pipe_ends) {
      ::fcntl(fd, F_SETFL, O_NONBLOCK);  // NOLINT(cppcoreguidelines-pro-type-vararg)
      ::fcntl(fd, F_SETFD, FD_CLOEXEC);  // NOLINT(cppcoreguidelines-pro-type-vararg)
    }
  }
  struct sigaction a{};
  a.sa_handler = on;
  a.sa_flags = SA_RESTART;
  sigemptyset(&a.sa_mask);
  return std::ranges::all_of(all, [&](int s) { return ::sigaction(s, &a, nullptr) == 0; });
#endif
}

// take gives one that came, from 1, or 0.
inline int take() {
  for (unsigned i = 0; i < 6; i++)
    if ((came.fetch_and(~(1U << i)) & (1U << i)) != 0) return static_cast<int>(i) + 1;
  return 0;
}

inline int wait(int within) {
  const Until end(within);
  for (;;) {
    if (const int s = take(); s != 0) return s;
    const int left = end.left();
    if (left == 0) return timeout;
#ifdef _WIN32
    std::this_thread::sleep_for(std::chrono::milliseconds(std::min(left, 10)));
#else
    pollfd p{.fd = pipe_ends[0], .events = POLLIN, .revents = 0};
    char drop[64];
    // Another task may take what woke this one, so it never waits long.
    if (::poll(&p, 1, std::min(left, 1000)) > 0 && ::read(pipe_ends[0], drop, sizeof drop) < 0 &&
        errno != EAGAIN && errno != EINTR)
      return timeout;
#endif
  }
}

}  // namespace signals
#endif

#ifdef BZ_PROCESS
// What std.os.exec binds.
namespace process {

// shell gives the status of the line, or -1. One that a signal ended has 128
// and the signal, as the shell itself reports it.
inline std::int64_t shell(const char* line) {
  std::fflush(nullptr);             // what this program wrote comes first
  const int r = std::system(line);  // NOLINT: running a shell is its purpose
  if (r == -1) return -1;
#ifdef _WIN32
  return static_cast<std::uint32_t>(r);
#else
  return WIFEXITED(r) ? WEXITSTATUS(r) : 128 + WTERMSIG(r);
#endif
}

}  // namespace process
#endif

#ifdef BZ_NET
#ifdef _WIN32
using Socket = SOCKET;
using SockLen = int;
inline bool bad_socket(Socket s) { return s == INVALID_SOCKET; }
inline void close_socket(Socket s) { ::closesocket(s); }
#else
using Socket = int;
using SockLen = ::socklen_t;
inline bool bad_socket(Socket s) { return s < 0; }
inline void close_socket(Socket s) { ::close(s); }
#endif

// await waits until s has one of the events, ms milliseconds at most, and gives
// what poll does.
inline int await(Socket s, short events, int ms) {
#ifdef _WIN32
  WSAPOLLFD p{.fd = s, .events = events, .revents = 0};
  return ::WSAPoll(&p, 1, ms);
#else
  pollfd p{.fd = s, .events = events, .revents = 0};
  return ::poll(&p, 1, ms);
#endif
}

namespace net {

// started is false when the platform's sockets cannot be used at all.
inline bool started() {
#ifdef _WIN32
  static const bool ok = [] {
    WSADATA wsa;
    return WSAStartup(MAKEWORD(2, 2), &wsa) == 0;
  }();
  return ok;
#else
  return true;
#endif
}

// What the last failed call on a socket means.
inline NetError_ why() {
#ifdef _WIN32
  switch (WSAGetLastError()) {
    case WSAEWOULDBLOCK: return NetError_::Wait_;
    case WSAECONNRESET:
    case WSAECONNABORTED:
    case WSAESHUTDOWN:
    case WSAENOTCONN:
    case WSAETIMEDOUT:
    case WSAECONNREFUSED: return NetError_::Closed_;
    case WSAEACCES: return NetError_::Denied_;
    case WSAEADDRINUSE: return NetError_::InUse_;
    default: return NetError_::Failed_;
  }
#else
  switch (errno) {
    case EAGAIN:
#if EWOULDBLOCK != EAGAIN
    case EWOULDBLOCK:
#endif
    case EINTR: return NetError_::Wait_;
    case ECONNRESET:
    case ECONNABORTED:
    case EPIPE:
    case ENOTCONN:
    case ETIMEDOUT:
    case ECONNREFUSED: return NetError_::Closed_;
    case EACCES:
    case EPERM: return NetError_::Denied_;
    case EADDRINUSE: return NetError_::InUse_;
    default: return NetError_::Failed_;
  }
#endif
}

}  // namespace net
#endif

#ifdef BZ_DNS
// What std.net.dns binds.
namespace dns {

inline std::int64_t lookup(const char* name) {
  if (!net::started()) return -1;
  addrinfo hints{};
  hints.ai_family = AF_INET;
  hints.ai_socktype = SOCK_STREAM;
  addrinfo* found = nullptr;
  if (::getaddrinfo(name, nullptr, &hints, &found) != 0 || found == nullptr) return -1;
  sockaddr_in a{};
  std::memcpy(&a, found->ai_addr, sizeof a);
  ::freeaddrinfo(found);
  return ntohl(a.sin_addr.s_addr);
}

inline const char* dotted(std::uint32_t a) {
  static thread_local char b[16];
  std::snprintf(b, sizeof b, "%u.%u.%u.%u", a >> 24U, (a >> 16U) & 255U, (a >> 8U) & 255U,
                a & 255U);
  return b;
}

}  // namespace dns
#endif

#ifdef BZ_UDP
// ------------------------------------------------------------------ datagrams

// What std.net.udp binds: a UDP socket over IPv4, on every address of the
// machine. The codes are the contract's.
namespace udp {

constexpr int denied = 1;
constexpr int in_use = 2;
constexpr int timeout = -3;
constexpr int failed = -4;

struct Port {
  Socket s;
};

struct Peer {
  std::uint32_t address;
  std::uint16_t port;
};

inline int why() {
  const NetError_ e = net::why();
  if (e == NetError_::Denied_) return denied;
  return e == NetError_::InUse_ ? in_use : 0;
}

inline void close(const Port* u) {
  close_socket(u->s);
  delete u;  // NOLINT(cppcoreguidelines-owning-memory): the contract's type owns it
}

// bind gives null after a failure, and says why in errno.
inline Port* bind(std::uint16_t port) {
  if (!net::started()) {
    errno = 0;
    return nullptr;
  }
  const Socket s = ::socket(AF_INET, SOCK_DGRAM, 0);
  if (bad_socket(s)) {
    errno = why();
    return nullptr;
  }
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_addr.s_addr = htonl(INADDR_ANY);
  a.sin_port = htons(port);
  if (::bind(s, reinterpret_cast<const sockaddr*>(&a), sizeof a) != 0) {
    const int e = why();
    close_socket(s);
    errno = e;
    return nullptr;
  }
  return new Port{s};  // NOLINT(cppcoreguidelines-owning-memory): released by close
}

inline int port(const Port* u) {
  sockaddr_in a{};
  SockLen n = sizeof a;
  if (::getsockname(u->s, reinterpret_cast<sockaddr*>(&a), &n) != 0) return failed;
  return ntohs(a.sin_port);
}

inline int receive(const Port* u, unsigned char* to, std::size_t cap, Peer* from, int within) {
  const Until end(within);
  int ready = await(u->s, POLLIN, within);
#ifndef _WIN32
  while (ready < 0 && errno == EINTR) ready = await(u->s, POLLIN, end.left());  // a signal
#endif
  if (ready == 0) return timeout;
  if (ready < 0) return failed;
  sockaddr_in a{};
  SockLen n = sizeof a;
  const auto got = ::recvfrom(u->s, reinterpret_cast<char*>(to), static_cast<int>(cap), 0,
                              reinterpret_cast<sockaddr*>(&a), &n);
  if (got < 0) return failed;
  *from = Peer{.address = ntohl(a.sin_addr.s_addr), .port = ntohs(a.sin_port)};
  return static_cast<int>(got);
}

inline int send(const Port* u, const Peer& to, const unsigned char* from, std::size_t n) {
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_addr.s_addr = htonl(to.address);
  a.sin_port = htons(to.port);
  const auto sent = ::sendto(u->s, reinterpret_cast<const char*>(from), static_cast<int>(n), 0,
                             reinterpret_cast<const sockaddr*>(&a), sizeof a);
  if (sent >= 0 && static_cast<std::size_t>(sent) == n) return 0;
  const int e = why();
  return e != 0 ? e : failed;
}

}  // namespace udp
#endif
