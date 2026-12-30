// ------------------------------------------------------------------ tests

// The runner prints the reason under the FAIL line of the test.
inline char test_reason[256];

inline bool test_fail(const char* where, const char* what) {
  std::snprintf(test_reason, sizeof test_reason, "%s: %s", where, what);
  return false;
}

#ifdef BZ_PROC
namespace proc {

// Out is a message being written: numbers in the program's own layout, since the
// child is the same executable, and before those of a list or a text how many.
struct Out {
  std::vector<unsigned char> b;
  void raw(const void* p, std::size_t n) {
    const auto* c = static_cast<const unsigned char*>(p);
    b.insert(b.end(), c, c + n);
  }
  template <class T>
    requires std::is_arithmetic_v<T>
  void put(T v) {
    raw(&v, sizeof v);
  }
  template <class T, std::size_t N>
  void put(const Array<T, N>& a) {
    raw(a.data, N * sizeof(T));
  }
  template <class C>  // a List or a Text
    requires requires(const C& xs) { xs.len; }
  void put(const C& xs) {
    put(static_cast<std::uint32_t>(xs.len));
    raw(xs.data, xs.len * sizeof xs.data[0]);
  }
};

// In reads a message; every read is bounds-checked and the first failure
// sticks, so a short or malformed message is never read past its end.
struct In {
  const unsigned char* p = nullptr;
  std::size_t n = 0;
  bool bad = false;
  bool fail() {
    bad = true;
    return false;
  }
  bool raw(void* dst, std::size_t k) {
    if (bad || k > n) return fail();
    if (k != 0) std::memcpy(dst, p, k);
    p += k;
    n -= k;
    return true;
  }
  template <class T>
    requires std::is_arithmetic_v<T>
  bool get(T& v) {
    return raw(&v, sizeof v);
  }
  bool get(bool& v) {
    unsigned char c = 0;
    if (!raw(&c, 1) || c > 1) return fail();
    v = c != 0;
    return true;
  }
  // One at a time: any byte is a number, but not a Bool.
  template <class T>
  bool each(T* to, std::size_t k) {
    return std::all_of(to, to + k, [this](T& x) { return get(x); });
  }
  template <class T, std::size_t N>
  bool get(Array<T, N>& a) {
    return each(a.data, N);
  }
  template <class T, std::size_t N>
  bool get(List<T, N>& xs) {
    std::uint32_t k = 0;
    if (!get(k) || k > N || !each(xs.data, k)) return fail();
    xs.len = k;
    return true;
  }
  template <std::size_t N>
  bool get(Text<N>& t) {
    std::uint32_t k = 0;
    if (!get(k) || k > N || !raw(t.data, k) || !valid_utf8({t.data, k})) return fail();
    t.len = k;
    return true;
  }
  bool done() const { return !bad && n == 0; }
};

// in_range reports whether v, or every one of a list or an array, lies in lo..=hi:
// what the child sent is checked like anything else from outside.
template <class T>
bool in_range(const T& v, i128 lo, i128 hi) {
  const auto in = [&](auto x) { return I(x) >= lo && I(x) <= hi; };
  if constexpr (std::is_integral_v<T>) {
    return in(v);
  } else {
    return std::all_of(v.data, v.data + v.len, in);
  }
}

// read_some and write_some move what the system does at once of the n bytes at p,
// and give how many; 0 or less when the other side is gone.
#ifdef _WIN32
using Fd = HANDLE;
inline DWORD at_once(std::size_t n) { return static_cast<DWORD>(n < (1U << 30U) ? n : 1U << 30U); }
inline std::ptrdiff_t read_some(Fd f, unsigned char* p, std::size_t n) {
  DWORD got = 0;
  return ReadFile(f, p, at_once(n), &got, nullptr) ? static_cast<std::ptrdiff_t>(got) : 0;
}
inline std::ptrdiff_t write_some(Fd f, const unsigned char* p, std::size_t n) {
  DWORD put = 0;
  return WriteFile(f, p, at_once(n), &put, nullptr) ? static_cast<std::ptrdiff_t>(put) : 0;
}
#else
using Fd = int;
inline std::ptrdiff_t read_some(Fd f, unsigned char* p, std::size_t n) {
  ssize_t got = 0;
  do got = ::read(f, p, n);
  while (got < 0 && errno == EINTR);
  return got;
}
inline std::ptrdiff_t write_some(Fd f, const unsigned char* p, std::size_t n) {
#ifdef MSG_NOSIGNAL
  const int flags = MSG_NOSIGNAL;  // a dead child is an error, not SIGPIPE
#else
  const int flags = 0;  // SO_NOSIGPIPE is set on the socket
#endif
  ssize_t put = 0;
  do put = ::send(f, p, n, flags);
  while (put < 0 && errno == EINTR);
  return put;
}
#endif

// whole has Some move all of the n bytes at p.
template <auto Some, class B>
bool whole(Fd f, B* p, std::size_t n) {
  while (n != 0) {
    const std::ptrdiff_t k = Some(f, p, n);
    if (k <= 0) return false;
    p += k;
    n -= static_cast<std::size_t>(k);
  }
  return true;
}

// A frame is a 4-byte length, a 4-byte function number, then the body.
constexpr std::uint32_t max_frame = 1U << 26U;

inline bool send_frame(Fd f, std::uint32_t fn, const std::vector<unsigned char>& body) {
  unsigned char head[8];
  const auto len = static_cast<std::uint32_t>(body.size());
  std::memcpy(head, &len, 4);
  std::memcpy(head + 4, &fn, 4);
  return whole<write_some>(f, head, 8) && whole<write_some>(f, body.data(), body.size());
}

inline bool recv_frame(Fd f, std::uint32_t& fn, std::vector<unsigned char>& body) {
  unsigned char head[8];
  if (!whole<read_some>(f, head, 8)) return false;
  std::uint32_t len = 0;
  std::memcpy(&len, head, 4);
  std::memcpy(&fn, head + 4, 4);
  if (len > max_frame) return false;
  body.resize(len);
  return whole<read_some>(f, body.data(), len);
}

// spawn_mu serialises starting children: between creating a channel and
// starting the child that inherits it, another child would inherit it too.
inline std::mutex spawn_mu;

// Child is the process one library runs in. It is started on the first
// call, and again after it crashed, hung or sent something malformed.
class Child {
  const char* lib_;
#ifdef _WIN32
  using Process = HANDLE;
#else
  using Process = pid_t;
#endif
  Process child_{};  // zero when none runs
  Fd to_{};          // on Unix the same as from_
  Fd from_{};
  // The watchdog stops a call that outlives its deadline by killing the
  // child; the read in progress then fails.
  std::mutex wmu_;
  std::condition_variable wcv_;
  std::chrono::steady_clock::time_point deadline_;
  bool armed_ = false, fired_ = false, quit_ = false;
  std::thread watchdog_;

  bool spawn();

 public:
  std::mutex mu;

  explicit Child(const char* lib) : lib_(lib) {}
  Child(const Child&) = delete;
  Child& operator=(const Child&) = delete;
  ~Child() {
    {
      const std::scoped_lock lock(wmu_);
      quit_ = true;
    }
    wcv_.notify_all();
    if (watchdog_.joinable()) watchdog_.join();
    stop();
  }

  enum Outcome : std::uint8_t { Ok, Crashed, TimedOut };

  // call sends a request and waits for the answer, at most ms milliseconds
  // when ms > 0. Anything but Ok leaves no child running.
  Outcome call(std::uint32_t fn, const Out& req, std::vector<unsigned char>& resp,
               std::int64_t ms) {
    if (child_ == Process{} && !spawn()) return Crashed;
    if (ms > 0) arm(ms);
    std::uint32_t got_fn = 0;
    const bool ok = send_frame(to_, fn, req.b) && recv_frame(from_, got_fn, resp) && got_fn == fn;
    const bool fired = ms > 0 && disarm();
    if (ok && !fired) return Ok;
    stop();
    return fired ? TimedOut : Crashed;
  }

  // stop ends the child: closing its channel ends it if it is well, and
  // it is killed anyway, so a stuck child does not outlive the call.
  void stop() noexcept;

 private:
  void arm(std::int64_t ms) {
    const std::scoped_lock lock(wmu_);
    if (!watchdog_.joinable()) watchdog_ = std::thread([this] { watch(); });
    deadline_ = std::chrono::steady_clock::now() + std::chrono::milliseconds(ms);
    armed_ = true;
    fired_ = false;
    wcv_.notify_all();
  }
  bool disarm() {
    const std::scoped_lock lock(wmu_);
    armed_ = false;
    return fired_;
  }
  void watch() {
    std::unique_lock<std::mutex> lock(wmu_);
    while (!quit_) {
      if (!armed_) {
        wcv_.wait(lock);
        continue;
      }
      if (wcv_.wait_until(lock, deadline_) == std::cv_status::timeout && armed_ &&
          std::chrono::steady_clock::now() >= deadline_) {
        fired_ = true;
        armed_ = false;
        terminate();
      }
    }
  }
  void terminate() const noexcept;  // kills the one that runs, and leaves the rest to stop
};

#ifdef _WIN32
// Handle is closed when it goes, unless another has taken what is in it.
struct Handle {
  HANDLE h = nullptr;
  Handle() = default;
  Handle(const Handle&) = delete;
  Handle& operator=(const Handle&) = delete;
  ~Handle() {
    if (h != nullptr) CloseHandle(h);
  }
};

inline bool Child::spawn() {
  const std::scoped_lock lock(spawn_mu);
  SECURITY_ATTRIBUTES sa{sizeof sa, nullptr, TRUE};
  Handle in_r, in_w, out_r, out_w;
  if (!CreatePipe(&in_r.h, &in_w.h, &sa, 0) || !CreatePipe(&out_r.h, &out_w.h, &sa, 0))
    return false;
  SetHandleInformation(in_w.h, HANDLE_FLAG_INHERIT, 0);  // the parent's ends stay here
  SetHandleInformation(out_r.h, HANDLE_FLAG_INHERIT, 0);
  wchar_t self[32768];
  const DWORD k = GetModuleFileNameW(nullptr, self, 32768);
  std::wstring cmd = L"\"";
  cmd.append(self, k);
  cmd += L"\" --blaise-child ";
  for (const char* c = lib_; *c != 0; c++) cmd += static_cast<wchar_t>(*c);
  STARTUPINFOW si{};
  si.cb = sizeof si;
  si.dwFlags = STARTF_USESTDHANDLES;
  si.hStdInput = in_r.h;
  si.hStdOutput = out_w.h;
  si.hStdError = GetStdHandle(STD_ERROR_HANDLE);
  PROCESS_INFORMATION pi{};
  if (k == 0 || k == 32768 ||
      !CreateProcessW(self, cmd.data(), nullptr, nullptr, TRUE, 0, nullptr, nullptr, &si, &pi))
    return false;
  CloseHandle(pi.hThread);
  child_ = pi.hProcess;
  to_ = std::exchange(in_w.h, nullptr);
  from_ = std::exchange(out_r.h, nullptr);
  return true;
}
inline void Child::terminate() const noexcept { TerminateProcess(child_, 1); }
inline void Child::stop() noexcept {
  if (child_ == nullptr) return;
  CloseHandle(to_);
  CloseHandle(from_);
  terminate();
  WaitForSingleObject(child_, INFINITE);
  CloseHandle(child_);
  child_ = nullptr;
}
#else
inline bool Child::spawn() {
  const std::scoped_lock lock(spawn_mu);
  int sv[2];
#ifdef SOCK_CLOEXEC
  if (::socketpair(AF_UNIX, SOCK_STREAM | SOCK_CLOEXEC, 0, sv) != 0) return false;
#else
  if (::socketpair(AF_UNIX, SOCK_STREAM, 0, sv) != 0) return false;
  ::fcntl(sv[0], F_SETFD, FD_CLOEXEC);
  ::fcntl(sv[1], F_SETFD, FD_CLOEXEC);
#endif
#ifdef SO_NOSIGPIPE
  const int one = 1;
  ::setsockopt(sv[0], SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof one);
#endif
  char self[4096];
#ifdef __APPLE__
  std::uint32_t size = sizeof self;
  const bool found = _NSGetExecutablePath(self, &size) == 0;
#else
  const ssize_t k = ::readlink("/proc/self/exe", self, sizeof self - 1);
  const bool found = k > 0;
  if (found) self[k] = 0;
#endif
  posix_spawn_file_actions_t fa;
  posix_spawn_file_actions_init(&fa);
  posix_spawn_file_actions_adddup2(&fa, sv[1], 0);
  posix_spawn_file_actions_adddup2(&fa, sv[1], 1);
  char flag[] = "--blaise-child";
  std::string lib(lib_);
  char* const argv[] = {self, flag, lib.data(), nullptr};
  pid_t pid = -1;
  const bool ok = found && posix_spawn(&pid, self, &fa, nullptr, argv, environ) == 0;
  posix_spawn_file_actions_destroy(&fa);
  ::close(sv[1]);  // dup2 cleared close-on-exec on the child's 0 and 1 only
  if (!ok) {
    ::close(sv[0]);
    return false;
  }
  child_ = pid;
  to_ = from_ = sv[0];
  return true;
}
inline void Child::terminate() const noexcept {
  if (child_ > 0) ::kill(child_, SIGKILL);  // 0 would be this program and its group
}
inline void Child::stop() noexcept {
  if (child_ == 0) return;
  ::close(to_);
  terminate();
  int status = 0;
  while (::waitpid(child_, &status, 0) < 0 && errno == EINTR) {
  }
  child_ = 0;
}
#endif

// child_channel makes the inherited stdin and stdout the child's channel
// to the program, and points the library's own stdout at stderr so that
// nothing it prints can be read as an answer.
#ifdef _WIN32
inline void child_channel(Fd& in, Fd& out) {
  // The C runtime's fds 0 and 1 own the pipe handles: redirecting them
  // closes those, so the channel keeps duplicates of its own.
  const HANDLE self = GetCurrentProcess();
  DuplicateHandle(self, GetStdHandle(STD_INPUT_HANDLE), self, &in, 0, FALSE, DUPLICATE_SAME_ACCESS);
  DuplicateHandle(self, GetStdHandle(STD_OUTPUT_HANDLE), self, &out, 0, FALSE,
                  DUPLICATE_SAME_ACCESS);
  _dup2(2, 1);
  SetStdHandle(STD_OUTPUT_HANDLE, GetStdHandle(STD_ERROR_HANDLE));
  const int nul = _open("NUL", _O_RDONLY);
  if (nul >= 0) {
    _dup2(nul, 0);
    _close(nul);
  }
  SetStdHandle(STD_INPUT_HANDLE, reinterpret_cast<HANDLE>(_get_osfhandle(0)));
}
#else
inline void child_channel(Fd& in, Fd& out) {
  in = ::dup(0);
  out = in;
  ::dup2(2, 1);
  const int nul = ::open("/dev/null", O_RDONLY);
  if (nul >= 0) {
    ::dup2(nul, 0);
    ::close(nul);
  }
  ::signal(SIGPIPE, SIG_DFL);
}
#endif

// serve is the child's main: it answers requests with f until the
// program closes the channel, and returns the exit code. f reads a request
// and writes the answer; false means the request was malformed.
template <class F>
int serve(F f) {
  Fd in{};
  Fd out{};
  child_channel(in, out);
  std::vector<unsigned char> req;
  std::uint32_t fn = 0;
  while (recv_frame(in, fn, req)) {
    In i{.p = req.data(), .n = req.size()};
    Out o;
    if (!f(fn, i, o) || !send_frame(out, fn, o.b)) return 2;
  }
  return 0;
}

}  // namespace proc
#endif

#endif  // BZ_FREESTANDING

}  // namespace bz
