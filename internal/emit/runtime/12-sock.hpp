#ifdef BZ_SOCK
// The sockets of Net (spec 12.1): an accept, a read, a write and a connect wait, each
// with its deadline. docs/light-network.md has the design, the races R1 to R15 and why
// it is so. In short:
//
//   - A socket is registered with its event source once, at its first wait, and
//     its events say that something changed (they are edges).
//   - Each side of a slot, in and out, has a mark. Dry says that a call would find
//     nothing. It is written before a call and never after one, so that an event
//     which comes during the call is not wiped.
//   - Who waits leaves a ticket in the side. Who takes it out, under the slot's
//     lock, is the only one to wake it, and does so with no lock held.
//   - A side is busy from the start of a call to its end, waits included. The
//     descriptor stays open that long: the last to leave a closed slot closes it.
//   - Of the locks of the slots and that of the table, nobody holds two.
namespace sock {

#ifndef BZ_NET_MAX
#define BZ_NET_MAX 256
#endif

#ifdef _WIN32
using PollFd = WSAPOLLFD;
#else
using PollFd = pollfd;
#endif

// Which source: a kqueue without EVFILT_USER cannot be roused, and one whose
// events carry 32 bits cannot tell the generation.
#ifdef BZ_NET_EPOLL
#define BZ_SOCK_EPOLL 1
#elif defined(BZ_NET_KQUEUE) && defined(EVFILT_USER) && UINTPTR_MAX > 0xFFFFFFFFU
#define BZ_SOCK_KQUEUE 1
#else
#define BZ_SOCK_POLL 1
#endif

using clock = std::chrono::steady_clock;
constexpr std::uint64_t never = ~std::uint64_t{0};

inline std::uint64_t in_us(clock::time_point t) {
  return static_cast<std::uint64_t>(
      std::chrono::duration_cast<std::chrono::microseconds>(t.time_since_epoch()).count());
}
inline std::uint64_t now_us() { return in_us(clock::now()); }
inline std::uint64_t now_ms() { return now_us() / 1000; }

// The waits of threads and of light tasks: who wakes one does not ask which it is.
using task::close;
using task::How;
using task::open;
using task::sleep;
using task::Sleeper;
using task::sleeper;
using task::Ticket;
using task::wake;

// ------------------------------------------------------------------ the system

// send_some sends what the system takes of n bytes; negative when it failed.
inline std::ptrdiff_t send_some(Socket s, const unsigned char* p, std::size_t n) {
  const int ask = static_cast<int>(std::min(n, std::size_t{1} << 30U));
#ifdef MSG_NOSIGNAL
  const int flags = MSG_NOSIGNAL;
#else
  const int flags = 0;  // SO_NOSIGPIPE is set on the socket
#endif
  return ::send(s, reinterpret_cast<const char*>(p), ask, flags);
}

// prepare makes a socket never block, and a connection send at once and
// report a peer that went away as an error instead of a signal.
inline bool prepare(Socket s, bool conn) {
#ifdef _WIN32
  u_long on = 1;
  if (ioctlsocket(s, FIONBIO, &on) != 0) return false;
#else
  const int flags = ::fcntl(s, F_GETFL, 0);  // NOLINT(cppcoreguidelines-pro-type-vararg)
  // NOLINTNEXTLINE(cppcoreguidelines-pro-type-vararg, bugprone-signed-bitwise): the flags are ints
  if (flags < 0 || ::fcntl(s, F_SETFL, flags | O_NONBLOCK) != 0) return false;
#endif
  if (conn) {
    const int one = 1;
    ::setsockopt(s, IPPROTO_TCP, TCP_NODELAY, reinterpret_cast<const char*>(&one), sizeof one);
#ifdef SO_NOSIGPIPE
    ::setsockopt(s, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof one);
#endif
  }
  return true;
}

inline bool interrupted() {
#ifdef _WIN32
  return false;
#else
  return errno == EINTR;
#endif
}

// address reads one written in numbers.
inline bool address(std::string_view written, std::uint16_t port, sockaddr_in& to) {
  char text[32];
  if (written.size() >= sizeof text) return false;
  std::memcpy(text, written.data(), written.size());
  text[written.size()] = 0;
  to.sin_family = AF_INET;
  to.sin_port = htons(port);
  return ::inet_pton(AF_INET, text, &to.sin_addr) == 1;
}

// ------------------------------------------------------------------ the slots

// Lock is held for a few instructions only. To take one that is free is part of who does:
// a call of a socket takes one five times or more.
class Lock {
  std::atomic<bool> held_ = false;
  [[gnu::noinline]] void wait() noexcept {
    for (unsigned n = 0;; ++n) {
      if (!held_.load(std::memory_order_relaxed) &&
          !held_.exchange(true, std::memory_order_acquire))
        return;
      if (n >= 64) std::this_thread::yield();
    }
  }

 public:
  [[gnu::always_inline]] void lock() noexcept {
    if (held_.exchange(true, std::memory_order_acquire)) wait();
  }
  void unlock() noexcept { held_.store(false, std::memory_order_release); }
};

// Try: a call may find something. Dry: it would not, and once the side is
// registered only an event changes that. Over: the other side ended, or the line
// broke, which is told once and so is kept.
enum class Mark : std::uint8_t { Try, Dry, Over };

// Shut: closed, while someone is still at it. Closing: closed, while the other
// side may still send.
enum class Kind : std::uint8_t { Free, Listener, Conn, Shut, Closing };

// For is the side of the socket that a call waits for: its own, but with TLS a
// write may wait for something to come, and a read for room.
enum class For : std::uint8_t { Own, In, Out };

struct Side {
  bool busy = false;
  Mark mark = Mark::Try;
  bool on = false;  // registered; with poll, only while someone waits
  For what = For::Own;
  Ticket who;

  // The rules of the mark, under the slot's lock. Around a call: Dry before it, for an
  // event during the call to change, and after it what the call found (called_l).
  Mark ask() { return std::exchange(mark, Mark::Dry); }
  // may_find: another call may find something. The end stays.
  void may_find() {
    if (mark == Mark::Dry) mark = Mark::Try;
  }
  // dry: a call would find nothing, and an event is still to come.
  bool dry() const { return mark == Mark::Dry && on; }
};

#ifdef BZ_TLS
// Bytes that wait to be sent, past which nothing more is read or taken.
constexpr std::size_t most_out = std::size_t{1} << 16U;

// Tls is the session of a connection. It writes to out and not to the socket: so what
// was encrypted is sent as it is, whatever the program gives next. Its lock is held for a
// call of OpenSSL and for sending what that wrote, never while anyone waits, and is taken
// before the slot's.
struct Tls {
  Mutex m;
  std::uint32_t slot = 0;
  std::unique_ptr<SSL, pki::Free<SSL_free>> session;
  std::vector<unsigned char> out;
  std::size_t sent = 0;      // of out
  bool broken = false;       // the line is, and nothing more can be sent
  std::array<Ticket, 2> up;  // who waited for out to be empty, to be woken
};
#endif

struct alignas(128) Slot {
  Lock m;  // all of these
  Kind kind = Kind::Free;
  bool conn = false;
  bool known = false;     // to the source, for one side at least
  std::uint32_t gen = 1;  // a zero Id is never live
  Socket s{};
  std::uint32_t users = 0;  // who is at it beside the two sides
#ifdef BZ_TLS
  std::uint32_t pulls = 0;  // how often its session got bytes
  bool owed = false;        // the session has bytes that the socket did not take
  bool sending = false;     // who asked the source sends them
#endif
  Side in;                  // to read, and to accept
  Side out;                 // to write, and to connect
  std::uint64_t heard = 0;  // when something last came, in ms
#ifdef BZ_TLS
  std::unique_ptr<Tls> tls;
  tls::Context context;  // of a listener: what its connections start from
#endif

  // The table's lock has these. A place in a list is a slot's number and one.
  std::uint32_t next = 0;
  std::uint32_t before = 0;
  std::uint32_t hungrier = 0;
  bool hungry = false;
  bool lined = false;       // in a line of those that are Closing
  std::uint8_t line = 0;    // which
  bool served = false;      // someone reads from it, or ends it
  bool quiet = false;       // nothing came since it was closed
  std::uint64_t until = 0;  // in ms

  // at_it: someone is at it, so its socket stays open.
  bool at_it() const { return in.busy || out.busy || users != 0; }
  // left: it was closed, and the last who was at it has gone and is to end it.
  bool left() const { return kind == Kind::Shut && !at_it(); }
  // expire has all that names the slot name nothing any more.
  void expire() {
    if (++gen == 0) gen = 1;
  }
};

struct Table {
  // The slots, made when they are first used, so that memory for many that never
  // are is not touched.
  alignas(Slot) unsigned char mem[BZ_NET_MAX * sizeof(Slot)];
  std::atomic<std::uint32_t> fresh = 0;  // those from here on were never used
  Lock m;
  std::uint32_t free = 0;    // the free ones
  std::uint32_t hungry = 0;  // the listeners that found no free one
  // Those that are Closing, the first to end first: the ones that listen for what
  // still comes, and with TLS the ones that still send.
  struct Line {
    std::uint32_t first = 0;
    std::uint32_t last = 0;
  };
  std::array<Line, 2> lines;
  std::atomic<std::uint64_t> soonest = 0;  // when the first ends; 0 with none
};

// table, and Named below, are part of who asks: each call of a socket starts there, and
// what the compiler makes a function of its own is 1 to 3% of it.
[[gnu::always_inline]] inline Table& table() {
  static Table t;
  return t;
}

// at is part of who asks, as table is.
[[gnu::always_inline]] inline Slot& at(std::uint32_t i) {
  return *std::launder(reinterpret_cast<Slot*>(table().mem + (i * sizeof(Slot))));
}

// kind_of is the kind of a slot that an open socket named by an IdT has.
template <class IdT>
constexpr Kind kind_of = std::is_same_v<IdT, Listener_> ? Kind::Listener : Kind::Conn;

// Named is the slot that a Listener or a Conn names, with its lock held. There is none
// when that was closed.
struct Named {
  Slot* sl = nullptr;
  std::unique_lock<Lock> held;

  [[gnu::always_inline]] Named(std::uint32_t slot, std::uint32_t gen, Kind kind) {
    if (slot >= table().fresh.load()) return;
    Slot& is = at(slot);
    held = std::unique_lock<Lock>(is.m);
    if (is.kind == kind && is.gen == gen) sl = &is;
  }
  template <class IdT>
  explicit Named(IdT id) : Named(id.slot, id.gen, kind_of<IdT>) {}
};

inline std::uint64_t tag(std::uint32_t i, std::uint32_t gen) {
  return (static_cast<std::uint64_t>(gen) << 32U) | i;
}

// ------------------------------------------------------------------ the sources

// Told is what an event says of a socket.
struct Told {
  std::uint64_t tag = 0;
  bool in = false;
  bool out = false;
  bool in_over = false;
  bool out_over = false;
};

constexpr std::size_t batch = 256;  // events taken at once
constexpr std::uint64_t rouser = never;

struct Room {
  std::size_t n = 0;
  bool roused = false;
  std::array<Told, batch> told;
#ifdef BZ_SOCK_POLL
  std::vector<PollFd> fds;
  std::vector<std::uint64_t> tags;
#endif
};

struct alignas(128) Source {
#ifdef BZ_SOCK_POLL
  Socket up{};  // a socket to itself, which ends a sleep
#else
  int q = -1;
#endif
#ifdef BZ_SOCK_EPOLL
  int up = -1;
#endif
  std::atomic<bool> taken = false;       // someone sleeps in it, or is about to
  std::atomic<bool> asking = false;      // someone looks, and does not wait
  std::atomic<std::uint64_t> asked = 0;  // when, in us
  Room bed;                              // of who sleeps
  Room desk;                             // of who asks
};

struct Sources {
  Source* all = nullptr;
  std::uint32_t n = 0;
};
inline Sources& sources() {
  static Sources s;
  return s;
}

inline bool open_source(Source& s) {
#ifdef BZ_SOCK_EPOLL
  s.q = ::epoll_create1(EPOLL_CLOEXEC);
  s.up = ::eventfd(0, EFD_CLOEXEC | EFD_NONBLOCK);
  epoll_event ev{};
  ev.events = EPOLLIN | EPOLLET;  // each write is an edge: it is never read
  ev.data.u64 = rouser;
  return s.q >= 0 && s.up >= 0 && ::epoll_ctl(s.q, EPOLL_CTL_ADD, s.up, &ev) == 0;
#elif defined(BZ_SOCK_KQUEUE)
  s.q = ::kqueue();
  struct kevent ev{};
  // NOLINTNEXTLINE(performance-no-int-to-ptr): kqueue carries the tag in a pointer
  EV_SET(&ev, 0, EVFILT_USER, EV_ADD | EV_CLEAR, 0, 0, reinterpret_cast<void*>(rouser));
  return s.q >= 0 && ::kevent(s.q, &ev, 1, nullptr, 0, nullptr) == 0;
#else
  s.up = ::socket(AF_INET, SOCK_DGRAM, 0);
  if (bad_socket(s.up)) return false;
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
  socklen_t len = sizeof a;
  return ::bind(s.up, reinterpret_cast<const sockaddr*>(&a), sizeof a) == 0 &&
         ::getsockname(s.up, reinterpret_cast<sockaddr*>(&a), &len) == 0 &&
         ::connect(s.up, reinterpret_cast<const sockaddr*>(&a), sizeof a) == 0 &&
         prepare(s.up, false);
#endif
}

// set_up makes n sources, before the first socket. With poll there is one: it goes
// over all sockets at each call.
inline bool set_up(std::uint32_t n) {
#ifdef BZ_SOCK_POLL
  n = 1;
#endif
  Sources& all = sources();
  auto* made = new Source[n];  // NOLINT(cppcoreguidelines-owning-memory): never freed
  for (std::uint32_t k = 0; k < n; ++k)
    if (!open_source(made[k])) return false;
  all.all = made;
  all.n = n;
  return true;
}

inline Source& source_of(std::uint32_t i) { return sources().all[i % sources().n]; }

// rouse ends the sleep in source k, or the next one when it has not begun.
inline void rouse(std::uint32_t k) {
  const Source& s = sources().all[k];
#ifdef BZ_SOCK_EPOLL
  const std::uint64_t one = 1;
  [[maybe_unused]] const auto told = ::write(s.up, &one, sizeof one);
#elif defined(BZ_SOCK_KQUEUE)
  struct kevent ev{};
  // NOLINTNEXTLINE(performance-no-int-to-ptr)
  EV_SET(&ev, 0, EVFILT_USER, 0, NOTE_TRIGGER, 0, reinterpret_cast<void*>(rouser));
  ::kevent(s.q, &ev, 1, nullptr, 0, nullptr);
#else
  ::send(s.up, "", 1, 0);
#endif
}

// enlist has the source tell of a side of slot i from now on. What is there
// already is told too. The caller holds the slot.
inline bool enlist(std::uint32_t i, Slot& sl, bool out) {
  const Source& s = source_of(i);
  Side& side = out ? sl.out : sl.in;
#ifdef BZ_SOCK_EPOLL
  epoll_event ev{};
  ev.events = EPOLLET;
  if (!out || sl.in.on) ev.events |= EPOLLIN | EPOLLRDHUP;
  if (out || sl.out.on) ev.events |= EPOLLOUT;
  ev.data.u64 = tag(i, sl.gen);
  if (::epoll_ctl(s.q, sl.known ? EPOLL_CTL_MOD : EPOLL_CTL_ADD, sl.s, &ev) != 0) return false;
#elif defined(BZ_SOCK_KQUEUE)
  struct kevent ev{};
  EV_SET(&ev, sl.s, out ? EVFILT_WRITE : EVFILT_READ, EV_ADD | EV_CLEAR, 0, 0,
         // NOLINTNEXTLINE(performance-no-int-to-ptr)
         reinterpret_cast<void*>(tag(i, sl.gen)));
  if (::kevent(s.q, &ev, 1, nullptr, 0, nullptr) != 0) return false;
#endif
  side.on = true;
  sl.known = true;
#ifdef BZ_SOCK_POLL
  if (s.taken.load()) rouse(i % sources().n);  // it sleeps without this one
#else
  (void)s;
#endif
  return true;
}

// gather asks s for what happened and waits up to ms for it, for ever when it is
// negative. It gives how many sockets are told of.
inline std::size_t gather(const Source& s, Room& r, [[maybe_unused]] std::uint32_t k, int ms) {
  r.n = 0;
  r.roused = false;
#ifdef BZ_SOCK_EPOLL
  std::array<epoll_event, batch> evs;  // NOLINT(cppcoreguidelines-pro-type-member-init)
  const int got = ::epoll_wait(s.q, evs.data(), static_cast<int>(evs.size()), ms);
  for (int e = 0; e < got; ++e) {
    const std::uint32_t is = evs[static_cast<std::size_t>(e)].events;
    const std::uint64_t t = evs[static_cast<std::size_t>(e)].data.u64;
    if (t == rouser) {
      r.roused = true;
      continue;
    }
    const bool broken = (is & (EPOLLHUP | EPOLLERR)) != 0;
    r.told[r.n++] = {
        .tag = t,
        .in = broken || (is & (EPOLLIN | EPOLLRDHUP)) != 0,
        .out = broken || (is & EPOLLOUT) != 0,
        .in_over = broken || (is & EPOLLRDHUP) != 0,
        .out_over = broken,
    };
  }
#elif defined(BZ_SOCK_KQUEUE)
  std::array<struct kevent, batch> evs;  // NOLINT(cppcoreguidelines-pro-type-member-init)
  timespec ts{};
  ts.tv_sec = static_cast<time_t>(ms / 1000);
  ts.tv_nsec = static_cast<long>(ms % 1000) * 1000000L;
  const int got =
      ::kevent(s.q, nullptr, 0, evs.data(), static_cast<int>(evs.size()), ms < 0 ? nullptr : &ts);
  for (int e = 0; e < got; ++e) {
    const struct kevent& ev = evs[static_cast<std::size_t>(e)];
    if (ev.filter == EVFILT_USER) {
      r.roused = true;
      continue;
    }
    const bool over = (static_cast<unsigned>(ev.flags) & static_cast<unsigned>(EV_EOF)) != 0;
    const bool out = ev.filter == EVFILT_WRITE;
    r.told[r.n++] = {
        .tag = static_cast<std::uint64_t>(reinterpret_cast<std::uintptr_t>(ev.udata)),
        .in = !out,
        .out = out,
        .in_over = !out && over,
        .out_over = out && over,
    };
  }
#else
  r.fds.clear();
  r.tags.clear();
  PollFd up{};
  up.fd = s.up;
  up.events = POLLIN;
  r.fds.push_back(up);
  r.tags.push_back(rouser);
  for (std::uint32_t i = k; i < table().fresh.load(); i += sources().n) {
    Slot& sl = at(i);
    const std::scoped_lock g(sl.m);
    if (!sl.in.on && !sl.out.on) continue;
    PollFd p{};
    p.fd = sl.s;
    p.events = static_cast<short>((sl.in.on ? POLLIN : 0) | (sl.out.on ? POLLOUT : 0));
    r.fds.push_back(p);
    r.tags.push_back(tag(i, sl.gen));
  }
  BZ_POINT("listed");
#ifdef _WIN32
  const int got = WSAPoll(r.fds.data(), static_cast<ULONG>(r.fds.size()), ms);
#else
  const int got = ::poll(r.fds.data(), static_cast<nfds_t>(r.fds.size()), ms);
#endif
  if (got <= 0) return 0;
  char bin[64];
  if (r.fds[0].revents != 0) {
    r.roused = true;
    while (::recv(s.up, bin, sizeof bin, 0) > 0) {
    }
  }
  // What does not fit is told the next time: poll repeats itself.
  for (std::size_t e = 1; e < r.fds.size() && r.n < batch; ++e) {
    const auto is = r.fds[e].revents;
    if (is == 0) continue;
    const bool broken = (is & (POLLHUP | POLLERR | POLLNVAL)) != 0;
    r.told[r.n++] = {
        .tag = r.tags[e],
        .in = broken || (is & POLLIN) != 0,
        .out = broken || (is & POLLOUT) != 0,
        .in_over = (is & (POLLERR | POLLNVAL)) != 0,
        .out_over = (is & (POLLERR | POLLNVAL)) != 0,
    };
  }
#endif
  return r.n;
}

// ------------------------------------------------ slots that come and go

// feed tells one listener that found no free slot that there may be one.
inline void feed() {
  Table& t = table();
  for (;;) {
    std::uint32_t i = 0;
    {
      const std::scoped_lock g(t.m);
      if (t.hungry == 0) return;
      i = t.hungry - 1;
      t.hungry = at(i).hungrier;
      at(i).hungry = false;
    }
    Ticket who;
    {
      Slot& sl = at(i);
      const std::scoped_lock g(sl.m);
      if (sl.kind != Kind::Listener || !sl.in.busy) continue;  // it no longer waits
      sl.in.mark = Mark::Try;
      who = std::exchange(sl.in.who, {});
    }
    if (who.w != nullptr) wake(who);
    return;
  }
}

inline void soonest_l(Table& t) {
  std::uint64_t first = 0;
  for (const Table::Line& line : t.lines) {
    if (line.first == 0) continue;
    const std::uint64_t until = at(line.first - 1).until;
    if (first == 0 || until < first) first = until;
  }
  t.soonest.store(first);
}

inline void unline_l(Table& t, Slot& sl) {
  Table::Line& line = t.lines[sl.line];
  (sl.before != 0 ? at(sl.before - 1).next : line.first) = sl.next;
  (sl.next != 0 ? at(sl.next - 1).before : line.last) = sl.before;
  sl.next = sl.before = 0;
  sl.lined = false;
  soonest_l(t);
}

// linger keeps the closed slot i for ms more at most, in a line and in the caller's
// hands, while the other side takes what it is owed (out), or is read from until it is
// done too. The source tells of it, under the new generation, and who sleeps there is
// told when that may be for longer than it has. False when the source cannot.
inline bool linger(std::uint32_t i, bool out, std::uint64_t ms, bool quiet) {
  Slot& sl = at(i);
  {
    const std::scoped_lock g(sl.m);
    sl.kind = Kind::Closing;
    sl.in = {};
    sl.out = {};
    (out ? sl.out : sl.in).mark = Mark::Dry;
    if (!enlist(i, sl, out)) return false;
  }
  Table& t = table();
  bool first = false;
  {
    const std::scoped_lock g(t.m);
    sl.line = out ? 1 : 0;
    Table::Line& line = t.lines[sl.line];
    sl.until = now_ms() + ms;
    sl.quiet = quiet;
    sl.served = sl.lined = true;
    sl.before = line.last;
    (line.last != 0 ? at(line.last - 1).next : line.first) = i + 1;
    line.last = i + 1;
    first = sl.before == 0;
    if (first) soonest_l(t);
  }
  if (first && source_of(i).taken.load()) rouse(i % sources().n);
  return true;
}

// strip closes the socket of slot i, which is the caller's alone.
inline void strip(std::uint32_t i) {
  Slot& sl = at(i);
#ifdef BZ_TLS
  std::unique_ptr<Tls> gone;  // freed once the lock is not held
  tls::Context old;
#endif
  const std::scoped_lock g(sl.m);
#ifdef BZ_TLS
  gone = std::move(sl.tls);
  old = std::move(sl.context);
  sl.owed = false;
#endif
#ifdef BZ_SOCK_EPOLL
  // A child process may hold a copy, and epoll would go on telling of it.
  if (sl.known) ::epoll_ctl(source_of(i).q, EPOLL_CTL_DEL, sl.s, nullptr);
#endif
#ifdef BZ_SOCK_POLL
  // Who sleeps in poll with it holds it open: the other side would not be told of the
  // end, and a port stay taken, until poll returns. On macOS the close itself may wait
  // for that, so the wake comes first. No poll can have it after this one: who makes the
  // list waits for the lock.
  if (source_of(i).taken.load()) rouse(i % sources().n);
#endif
  close_socket(sl.s);
  sl.expire();
  sl.kind = Kind::Free;
  sl.known = false;
  sl.in = {};
  sl.out = {};
}

// give makes slot i free, which was stripped or never filled.
inline void give(std::uint32_t i) {
  Table& t = table();
  {
    const std::scoped_lock g(t.m);
    Slot& sl = at(i);
    if (sl.lined) unline_l(t, sl);
    sl.served = false;
    sl.next = t.free;
    t.free = i + 1;
  }
  feed();
}

// end_slot closes the socket of slot i and makes the slot free.
inline void end_slot(std::uint32_t i) {
  strip(i);
  BZ_POINT("stripped");
  give(i);
}

constexpr std::uint32_t none = ~std::uint32_t{0};

// take gives a free slot, or that of a closed connection which is only kept in
// case more comes. One of those that someone serves is waited for: it is free in a
// moment, or can be taken, or more came. With none, the listener that asks is told
// when there is one.
inline std::uint32_t take(std::uint32_t listener = none) {
  Table& t = table();
  std::uint32_t i = none;
  for (;; std::this_thread::yield()) {
    const std::scoped_lock g(t.m);
    if (t.free != 0) {
      i = t.free - 1;
      t.free = at(i).next;
      at(i).next = 0;
      return i;
    }
    if (const std::uint32_t n = t.fresh.load(std::memory_order_relaxed); n < BZ_NET_MAX) {
      new (t.mem + (n * sizeof(Slot))) Slot;
      t.fresh.store(n + 1);
      return n;
    }
    bool served = false;
    for (std::uint32_t j = t.lines[0].first; j != 0 && i == none; j = at(j - 1).next) {
      if (at(j - 1).quiet && !at(j - 1).served) i = j - 1;
      served |= at(j - 1).quiet && at(j - 1).served;
    }
    if (i == none && served) continue;
    if (i == none) {
      if (listener != none && !at(listener).hungry) {
        at(listener).hungry = true;
        at(listener).hungrier = t.hungry;
        t.hungry = listener + 1;
      }
      return none;
    }
    unline_l(t, at(i));
    break;
  }
  strip(i);
  return i;
}

// Place is a slot taken for a socket that is still to be made. Both are given back unless
// fill put them to use.
struct Place {
  std::uint32_t i;
  Socket s = static_cast<Socket>(-1);  // none

  explicit Place(std::uint32_t listener = none) : i(take(listener)) {}
  Place(const Place&) = delete;
  Place& operator=(const Place&) = delete;
  ~Place() {
    if (i == none) return;
    if (!bad_socket(s)) close_socket(s);
    give(i);
  }
  // fill puts the socket in the slot, and names it.
  template <class IdT>
  IdT fill() {
    Slot& sl = at(i);
    const std::scoped_lock g(sl.m);
    sl.s = s;
    sl.kind = kind_of<IdT>;
    sl.conn = sl.kind == Kind::Conn;
    sl.heard = 0;
    IdT id;
    id.slot = std::exchange(i, none);
    id.gen = sl.gen;
    return id;
  }
};

constexpr std::uint64_t linger_ms = 2000;

#ifdef BZ_TLS
// post sends what OpenSSL wrote for slot i. False when the socket does not take all:
// its source then tells when it takes more. Who waited for the last of it is in x.up.
// The caller holds x.
inline bool post(std::uint32_t i, Tls& x) {
  Slot& sl = at(i);
  while (x.sent < x.out.size()) {
    Socket s{};
    {
      const std::scoped_lock g(sl.m);
      sl.out.ask();
      s = sl.s;
    }
    BZ_POINT("post");
    const auto put = send_some(s, x.out.data() + x.sent, x.out.size() - x.sent);
    if (put >= 0) {
      x.sent += static_cast<std::size_t>(put);
      continue;
    }
    if (net::why() == NetError_::Wait_) {
      if (interrupted()) continue;
      const std::scoped_lock g(sl.m);
      if (sl.out.mark != Mark::Dry) continue;
      sl.owed = true;
      if (sl.out.on || enlist(i, sl, true)) return false;
    }
    x.broken = true;
    break;
  }
  x.sent = 0;
  x.out.clear();
  if (x.out.capacity() > 4096) std::vector<unsigned char>().swap(x.out);
  BZ_POINT("posted");
  const std::scoped_lock g(sl.m);
  sl.owed = false;
  sl.out.may_find();
  if (sl.in.what == For::Out) x.up[0] = std::exchange(sl.in.who, {});
  if (sl.out.what == For::Out) x.up[1] = std::exchange(sl.out.who, {});
  return true;
}

#endif

inline void part(std::uint32_t i);

// Spill is how a reading away ended: nothing is left, or there may be more.
enum class Spill : std::uint8_t { None, More, Over };

// spill reads away what came to s, as long as there is any and left allows it.
inline Spill spill(Socket s, unsigned& left, bool& any) {
  char bin[4096];
  for (; left > 0; --left) {
    const auto got = ::recv(s, bin, sizeof bin, 0);
    if (got < 0 && net::why() == NetError_::Wait_) return Spill::None;
    if (got <= 0) return Spill::Over;
    any = true;
  }
  return Spill::More;
}

// serve goes on with a closed connection of which its event told, or whose time
// is up: it reads away what came, until the other side is done too. Who has begun
// already sees the mark when it is through. A worker does 16 reads at most, and has
// the source tell again of what is left: one who sends fast must not hold it.
#ifdef BZ_TLS
inline void bow(std::uint32_t i);
#endif
inline void serve(std::uint32_t i, bool mine = false) {
  Table& t = table();
  Slot& sl = at(i);
  bool any = false;
  unsigned left = 16;
  for (;; mine = false) {
    std::uint64_t until = 0;
    {
      const std::scoped_lock g(t.m);
      if (!mine) {
        if (!sl.lined || sl.served) return;
        sl.served = true;
      }
      until = sl.until;
    }
#ifdef BZ_TLS
    if (sl.tls) {
      bow(i);
      return;
    }
#endif
    Spill found = Spill::None;
    if (!mine) {
      Socket s{};
      {
        const std::scoped_lock g(sl.m);
        sl.in.mark = Mark::Dry;
        s = sl.s;
#ifdef BZ_SOCK_POLL
        enlist(i, sl, false);
#endif
      }
      found = spill(s, left, any);
      if (found == Spill::Over || now_ms() >= until) {
        end_slot(i);
        return;
      }
    }
    BZ_POINT("served");
    {
      const std::scoped_lock g(t.m);
      if (any) sl.quiet = false;
      sl.served = false;
    }
    const std::scoped_lock g(sl.m);
    if (sl.kind != Kind::Closing) return;
    if (found != Spill::More && sl.in.mark != Mark::Try) return;
    if (left > 0) continue;
    sl.in.mark = Mark::Dry;
    enlist(i, sl, false);  // registering again tells of what is there
    return;
  }
}

#ifdef BZ_TLS
// hush ends the session of a slot. It is freed once the lock is not held.
inline void hush(Slot& sl) {
  std::unique_ptr<Tls> gone;
  const std::scoped_lock g(sl.m);
  gone = std::move(sl.tls);
}

// bow goes on with a closed connection that still has something to send, its
// goodbye at last, and is in the caller's hands. After that it is as one without TLS.
inline void bow(std::uint32_t i) {
  Table& t = table();
  Slot& sl = at(i);
  bool done = false;
  {
    const std::scoped_lock g(sl.tls->m);
    done = post(i, *sl.tls);
    if (sl.tls->broken) done = false;
  }
  if (done) {
    hush(sl);
    {
      const std::scoped_lock g(t.m);
      unline_l(t, sl);
      sl.served = false;
    }
    part(i);
    return;
  }
  if (sl.tls->broken || now_ms() >= sl.until) {
    end_slot(i);
    return;
  }
  BZ_POINT("bowed");
  {
    const std::scoped_lock g(t.m);
    sl.served = false;
  }
  {
    const std::scoped_lock g(sl.m);
    if (sl.kind != Kind::Closing || sl.out.mark == Mark::Dry) return;
  }
  serve(i);  // it takes more by now
}
#endif

// sweep ends the closed connections whose time is up.
inline void sweep() {
  Table& t = table();
  if (t.soonest.load() == 0) return;
  const std::uint64_t now = now_ms();
  for (const Table::Line& line : t.lines) {
    for (;;) {
      std::uint32_t i = 0;
      {
        const std::scoped_lock g(t.m);
        if (line.first == 0) break;
        const Slot& sl = at(line.first - 1);
        if (sl.until > now || sl.served) break;
        i = line.first - 1;
      }
      serve(i);
    }
  }
}

// part ends slot i, which was closed and has nobody at it any more. To close the
// socket of a connection while bytes come in would have the system reset the line,
// and what was sent last, such as why it ends, could be lost. So the other side is
// told that no more comes, and is read from until it is done too, two seconds at
// most. One that has long said nothing is closed at once.
inline void part(std::uint32_t i) {
  const Slot& sl = at(i);
  if (sl.conn) {
    unsigned left = 16;
    bool any = false;
    const Spill found = spill(sl.s, left, any);
    const bool talks = sl.heard != 0 && now_ms() - sl.heard < linger_ms;
    if (found != Spill::Over && (any || talks)) {
#ifdef _WIN32
      ::shutdown(sl.s, SD_SEND);
#else
      ::shutdown(sl.s, SHUT_WR);
#endif
      if (linger(i, false, linger_ms, !any)) {
        serve(i, true);
        if (!any) feed();
        return;
      }
    }
  }
  end_slot(i);
}

// finish is part, but with TLS the goodbye comes first: what the socket does not
// take of it at once is sent by who asks the source, ten seconds at most.
inline void finish(std::uint32_t i) {
#ifdef BZ_TLS
  Slot& sl = at(i);
  if (sl.tls) {
    Tls& x = *sl.tls;
    bool done = false;
    {
      const std::scoped_lock g(x.m);
      if (SSL_is_init_finished(x.session.get()) == 1) SSL_shutdown(x.session.get());
      ERR_clear_error();
      done = post(i, x);
    }
    if (!done && linger(i, true, 10000, false)) {
      bow(i);
      return;
    }
    hush(sl);
  }
#endif
  part(i);
}

// ------------------------------------------------ what a source tells

// leave_l takes a user of the slot away; true when it was the last at a closed one.
inline bool leave_l(Slot& sl) {
  --sl.users;
  return sl.left();
}

#ifdef BZ_TLS
// send_owed sends what a session still has, when nobody waits to do it.
inline void send_owed(std::uint32_t i) {
  Slot& sl = at(i);
  Tls& x = *sl.tls;  // it stays: the caller counts as one who is there
  for (;;) {
    [[maybe_unused]] bool all = false;
    std::array<Ticket, 2> up;
    {
      const std::scoped_lock g(x.m);
      all = post(i, x);
      up = std::exchange(x.up, {});
    }
    wake(up.data(), up.size());
    BZ_POINT(all ? "sent" : "some");
    bool last = false;
    {
      const std::scoped_lock g(sl.m);
      // A write may have left more meanwhile, whose event found someone sending.
      if (sl.owed && sl.out.mark != Mark::Dry) continue;
      sl.sending = false;
      last = leave_l(sl);
    }
    if (last) finish(i);
    return;
  }
}
#endif

// tell notes one event in its slot, and wakes who waited for it. True when someone did.
inline bool tell(const Told& e, std::uint64_t now, task::Wakes& wk) {
  const auto i = static_cast<std::uint32_t>(e.tag);
  if (i >= table().fresh.load()) return false;
  std::array<Ticket, 2> up;  // one of each side
  std::size_t n = 0;
  bool closing = false;
  bool owed = false;
  {
    Slot& sl = at(i);
    const std::scoped_lock g(sl.m);
    if (sl.gen != static_cast<std::uint32_t>(e.tag >> 32U)) return false;  // closed since
    const auto side = [&](Side& a, bool over) {
      if (over)
        a.mark = Mark::Over;
      else
        a.may_find();
#ifdef BZ_SOCK_POLL
      a.on = false;
#endif
      const For own = &a == &sl.in ? For::In : For::Out;
      for (Side* w : {&sl.in, &sl.out})
        if (w->who.w != nullptr && (w->what == own || (w == &a && w->what == For::Own)))
          up[n++] = std::exchange(w->who, {});
    };
    if (e.in) {
      side(sl.in, e.in_over && sl.kind != Kind::Closing);
      sl.heard = now;
    }
    if (e.out) {
      [[maybe_unused]] const std::size_t had = n;
      side(sl.out, e.out_over);
#ifdef BZ_TLS
      if (sl.owed && sl.kind == Kind::Conn && n == had && !sl.sending) {
        owed = sl.sending = true;
        ++sl.users;
      }
#endif
    }
    closing = (e.in || e.out) && sl.kind == Kind::Closing;
  }
  if (n != 0) BZ_POINT("wake");
  for (std::size_t k = 0; k < n; ++k) task::claim(up[k], How::Event, wk);
  if (closing) serve(i);
#ifdef BZ_TLS
  if (owed) send_owed(i);
#else
  (void)owed;
#endif
  return n != 0;
}

// tell_all does so for all in r. True when someone was woken.
inline bool tell_all(const Room& r) {
  if (r.n == 0) return false;
  BZ_POINT("told");
  task::Wakes wk;  // of all: they are queued at once, and wake one worker at most
  bool any = false;
  const std::uint64_t now = now_ms();
  for (std::size_t e = 0; e < r.n; ++e) any |= tell(r.told[e], now, wk);
  return any;
}

// ask looks in source k and does not wait. Not if someone does or sleeps there.
inline bool ask(std::uint32_t k) {
  Source& s = sources().all[k];
  if (s.taken.load() || s.asking.exchange(true)) return false;
  BZ_POINT("ask");
  gather(s, s.desk, k, 0);
  // It was for one who went to sleep here meanwhile, and is told only once.
  if (s.desk.roused && s.taken.load()) rouse(k);
  s.asked.store(now_us(), std::memory_order_relaxed);
  BZ_POINT("asked");
  const bool any = tell_all(s.desk);
  s.asking.store(false);
  sweep();
  return any;
}

// The five that follow are the scheduler's (Elsewhere): the places where a worker
// sleeps, and what it asks between two tasks.

inline std::uint32_t home() {
  static std::atomic<std::uint32_t> all = 0;
  static thread_local const std::uint32_t mine = all.fetch_add(1);
  return mine % sources().n;
}

// claim gives a source in which no one sleeps to the caller; false: there is none.
inline bool claim(std::uint32_t& k) {
  const std::uint32_t n = sources().n;
  for (std::uint32_t j = 0; j < n; ++j) {
    k = (home() + j) % n;
    if (!sources().all[k].taken.load() && !sources().all[k].taken.exchange(true)) return true;
  }
  return false;
}

// sleep waits in k for an event, or until a time in ms; true when one came.
inline bool sleep(std::uint32_t k, std::uint64_t until) {
  sweep();
  if (const std::uint64_t end = table().soonest.load(); end != 0) until = std::min(until, end);
  int ms = -1;
  if (until < never - 1) {
    const std::uint64_t now = now_ms();
    // Up, not down: else the last part of a millisecond is no sleep at all.
    ms = until < now ? 0 : static_cast<int>(std::min<std::uint64_t>(until - now + 1, 3600000));
  }
  BZ_POINT("into");
  return gather(sources().all[k], sources().all[k].bed, k, ms) != 0;
}

// leave gives k back, and wakes those whose event came.
inline void leave(std::uint32_t k) {
  Source& s = sources().all[k];
  s.asked.store(now_us(), std::memory_order_relaxed);
  tell_all(s.bed);
  s.bed.n = 0;
  s.taken.store(false);
  sweep();
}

// look wakes those whose event came: in the caller's source, or in those of others
// that nobody asked for a while.
inline bool look(bool others) {
  if (!others) return ask(home());
  bool any = false;
  const std::uint64_t now = now_us();
  for (std::uint32_t j = 1; j < sources().n; ++j) {
    const std::uint32_t k = (home() + j) % sources().n;
    if (now > sources().all[k].asked.load(std::memory_order_relaxed) + 100) any |= ask(k);
  }
  return any;
}

// left_alone is for the watcher: it asks the sources nobody asked for 1 ms, whose
// workers are held by a long task.
inline void left_alone() {
  const std::uint64_t now = now_us();
  for (std::uint32_t k = 0; k < sources().n; ++k)
    if (now > sources().all[k].asked.load(std::memory_order_relaxed) + 1000) ask(k);
}

#if !defined(BZ_LIGHT) && !defined(BZ_SOCK_OWN)
inline void keeper(Sources& /*all*/) {
  for (;;) {
    std::uint32_t k = 0;
    if (!claim(k)) continue;  // it is the only one
    sleep(k, never);
    leave(k);
  }
}
#endif

// started makes the sources, and sees to it that someone sleeps in them. In a program
// with light tasks these are its workers. They have the sources before the first of them
// goes to sleep, whoever starts them, so these are made before main (BZ_SOCK_OWN: by a
// test itself). In other programs it is a thread, with one source.
#ifdef BZ_LIGHT
constexpr light::Elsewhere places{
    .take = claim,
    .sleep = sleep,
    .leave = leave,
    .rouse = rouse,
    .look = look,
    .left_alone = left_alone,
};
#ifndef BZ_SOCK_OWN
// NOLINTNEXTLINE(bugprone-throwing-static-initialization,cert-err58-cpp): it is noexcept
inline const bool placed = []() noexcept {
  if (!net::started() || !set_up(light::workers())) return false;
  light::sched().elsewhere.store(&places);
  return true;
}();
#endif
#endif
inline bool started() {
#ifdef BZ_SOCK_OWN
  return sources().n != 0;
#elif defined(BZ_LIGHT)
  return placed && light::start(BZ_STACK_MAX);
#else
  static const bool ok = net::started() && set_up(1) && task::spawn<keeper>(65536, sources());
  return ok;
#endif
}

// ------------------------------------------------------------------ a call

// Op is a read, an accept, a write or a connect under way, by a thread or by a
// light task: begin, then attempt until there is something, with arm, a wait and
// disarm between two, and end on every way out.
struct Op {
  std::uint32_t slot = 0;
  std::uint32_t gen = 0;
  Kind kind = Kind::Conn;
  bool out = false;
  bool on = false;     // it is at its side
  bool armed = false;  // its ticket is in the slot
  NetError_ why = NetError_::Wait_;
  For what = For::Own;      // it waits for
  std::uint32_t pulls = 0;  // of its session, when it had nothing to do

  Op() = default;
  template <class IdT>
  explicit Op(IdT id, bool o = false) : slot(id.slot), gen(id.gen), kind(kind_of<IdT>), out(o) {}

  Side& side(Slot& sl) const { return out ? sl.out : sl.in; }
};

// What a call did. Again: nothing, but the next may do something.
enum class Did : std::uint8_t { Some, End, Failed, Nothing, Again };

struct Got {
  Did did = Did::Nothing;
  bool more = false;  // Some, and there may be more at once
  NetError_ why = NetError_::Wait_;
  For what = For::Own;  // Nothing: it is to wait for
};

// called_l notes at a side of sl what a call found. was is the mark before it.
inline void called_l(Slot& sl, Side& side, Mark was, const Got& got) {
  switch (got.did) {
    case Did::Some:
      if (was == Mark::Over)
        side.mark = Mark::Over;
      else if (got.more)
        side.may_find();
      if (&side != &sl.in) break;
      if (!side.on) sl.heard = now_ms();
#ifdef BZ_TLS
      ++sl.pulls;
#endif
      break;
    case Did::End: side.mark = Mark::Over; break;
    case Did::Failed:
    case Did::Again: side.may_find(); break;
    case Did::Nothing: break;  // Dry, or what an event made of it meanwhile
  }
}

inline bool begin(Op& op) {
  const Named of(op.slot, op.gen, op.kind);
  if (of.sl == nullptr) {
    op.why = NetError_::Stale_;
    return false;
  }
  Side& side = op.side(*of.sl);
  if (side.busy) {
    op.why = NetError_::Invalid_;
    return false;
  }
  op.on = side.busy = true;
  return true;
}

// end leaves the side, if op is there. The last to leave a closed slot ends it.
inline void end(Op& op) {
  if (!std::exchange(op.on, false)) return;
  Slot& sl = at(op.slot);
  bool last = false;
  {
    const std::scoped_lock g(sl.m);
    Side& side = op.side(sl);
    side.busy = false;
    if (op.why == NetError_::Full_) side.mark = Mark::Try;  // it is still there
    last = sl.left();
  }
  BZ_POINT("ended");
  if (last) finish(op.slot);
}

#ifdef BZ_TLS
// speaks is the session of the connection that op is at, or null. It stays while op
// is there.
inline Tls* speaks(const Op& op) {
  Slot& sl = at(op.slot);
  const std::scoped_lock g(sl.m);
  return sl.tls.get();
}

// converse is attempt with TLS. Every call asks OpenSSL, which may hold bytes that
// the socket no longer tells of; whether to ask the socket is pull's to say.
template <class F>
Did converse(Op& op, F& call, Tls& x) {
  Slot& sl = at(op.slot);
  for (;;) {
    {
      const std::scoped_lock g(sl.m);
      if (sl.gen != op.gen) {
        op.why = NetError_::Stale_;
        return Did::Failed;
      }
    }
    BZ_POINT("call");
    Got got;
    bool sent = false;
    std::array<Ticket, 2> up;
    {
      const std::scoped_lock g(x.m);
      got = call.over(x);
      sent = post(op.slot, x);
      up = std::exchange(x.up, {});
      if (x.broken && got.did == Did::Nothing)
        got = {.did = Did::Failed, .why = NetError_::Closed_};
      const std::scoped_lock h(sl.m);
      op.pulls = sl.pulls;
    }
    wake(up.data(), up.size());
    BZ_POINT("called");
    op.why = got.why;
    op.what = got.what;
    if (got.did == Did::Again || (got.did == Did::Nothing && got.what == For::Out && sent))
      continue;
    return got.did;
  }
}
#endif

// attempt makes the call as often as it may do something. Nothing: it is to wait.
template <class F>
Did attempt(Op& op, F& call) {
#ifdef BZ_TLS
  if constexpr (requires(Tls& x) { call.over(x); })
    if (Tls* x = speaks(op); x != nullptr) return converse(op, call, *x);
#endif
  Slot& sl = at(op.slot);
  for (;;) {
    Mark was = Mark::Try;
    Socket s{};
    {
      const std::scoped_lock g(sl.m);
      Side& side = op.side(sl);
      if (sl.gen != op.gen) {
        op.why = NetError_::Stale_;
        return Did::Failed;
      }
      if (side.dry()) return Did::Nothing;
      was = side.ask();
      s = sl.s;
    }
    BZ_POINT("call");
    const Got got = call(s);
    BZ_POINT("called");
    const std::scoped_lock g(sl.m);
    Side& side = op.side(sl);
    called_l(sl, side, was, got);
    op.why = got.why;
    if (got.did == Did::Again) continue;
    // Nothing, but something came meanwhile, or it was closed.
    if (got.did == Did::Nothing && (side.mark != Mark::Dry || sl.gen != op.gen)) continue;
    return got.did;
  }
}

// arm leaves a ticket to be woken when something changes. Again: it did already.
inline Did arm(Op& op, const Ticket& t) {
  BZ_POINT("arm");
  Slot& sl = at(op.slot);
  const std::scoped_lock g(sl.m);
  Side& side = op.side(sl);
  const bool out = op.what == For::Own ? op.out : op.what == For::Out;
  const Side& told = out ? sl.out : sl.in;
  if (sl.gen != op.gen || told.mark != Mark::Dry) return Did::Again;
#ifdef BZ_TLS
  // Another call took what this one is to wait for: no event comes for it.
  if (op.what == For::In && sl.pulls != op.pulls) return Did::Again;
#endif
#ifdef BZ_SOCK_POLL
  // A connection that waits for a free slot would be told of without end.
  if (op.why == NetError_::Full_) {
    side.who = t;
    op.armed = true;
    return Did::Nothing;
  }
#endif
  // Registering comes first: once the ticket is there, another may have closed it.
  if (!told.on && !enlist(op.slot, sl, out)) {
    op.why = NetError_::Failed_;
    return Did::Failed;
  }
  side.what = op.what;
  side.who = t;
  op.armed = true;
  return Did::Nothing;
}

// disarm takes the ticket back, if op left one.
inline void disarm(Op& op) {
  if (!std::exchange(op.armed, false)) return;
  BZ_POINT("disarm");
  Slot& sl = at(op.slot);
  const std::scoped_lock g(sl.m);
  Side& side = op.side(sl);
  side.who = {};
  side.what = For::Own;
#ifdef BZ_SOCK_POLL
  // With TLS another call may wait for this side, or a session have more to send.
  if (sl.gen == op.gen && op.what == For::Own) side.on = false;
#endif
}

// Within is the deadline of a call, in ms.
struct Within {
  std::uint32_t ms = 0;
};

// run makes a call and waits, on a thread, until it did something or the deadline
// passes.
template <class F>
Did run(Op& op, F& call, clock::time_point dl) {
  for (bool late = false;;) {
    const Did did = attempt(op, call);
    if (did != Did::Nothing || late) return did;
    if (dl == clock::time_point{}) return did;  // it does not wait
    Sleeper& me = sleeper();
    const Ticket t = open(me);
    const Did armed = arm(op, t);
    if (armed != Did::Nothing) close(t);
    if (armed == Did::Failed) return armed;
    if (armed == Did::Again) continue;
    late = !sleep(me, t, dl);
    disarm(op);
  }
}

inline clock::time_point deadline(Within w) {
  return w.ms == 0 ? clock::time_point{} : clock::now() + std::chrono::milliseconds(w.ms);
}

// Step is a call of a program under way: made, which begins it, then waited for, by a
// thread (go) or by a light task (light::socket), and ended. Until its end the slot stays.
// over: there is nothing to wait for, and did says why.
template <class F>
struct Step {
  Op op;
  F call{};
  bool over = true;
  Did did = Did::Failed;

  Step() = default;
  Step(const Op& o, F f) : op(o), call(f) { over = !begin(op); }
  // done ends it, and says whether it did what it was for.
  bool done() {
    end(op);
    return did == Did::Some;
  }
};

template <class C>
auto go(C s, Within w) {
  if (!s.over) s.did = run(s.op, s.call, deadline(w));
  return s.end();
}

#ifdef BZ_TLS
// What a call of OpenSSL that did nothing is to do.
inline Got nothing(const Tls& x, int result) {
  const int e = SSL_get_error(x.session.get(), result);
  ERR_clear_error();
  switch (e) {
    case SSL_ERROR_WANT_READ:
    case SSL_ERROR_WANT_WRITE: return {.what = For::In};
    case SSL_ERROR_ZERO_RETURN: return {.did = Did::End, .why = NetError_::Closed_};
    // It was cut off, or what came is not what the other side sent.
    default: return {.did = Did::Failed, .why = NetError_::Failed_};
  }
}
#endif

inline Got failed() {
  const NetError_ e = net::why();
  if (e == NetError_::Wait_) return {.did = interrupted() ? Did::Again : Did::Nothing};
  return {.did = Did::Failed, .why = e};
}

struct Recv {
  std::uint8_t* to = nullptr;
  std::size_t room = 0;
  std::size_t n = 0;
  Got operator()(Socket s) {
    const std::size_t want = std::min(room, std::size_t{1} << 30U);
    const auto got = ::recv(s, reinterpret_cast<char*>(to), static_cast<int>(want), 0);
    if (got == 0) return {.did = Did::End, .why = NetError_::Closed_};
    if (got < 0) return failed();
    n = static_cast<std::size_t>(got);
    return {.did = Did::Some, .more = n == want};
  }
#ifdef BZ_TLS
  Got over(const Tls& x) {
    // Who only sends and takes no answer would have us keep more and more of them.
    if (x.out.size() - x.sent > most_out) return {.what = For::Out};
    SSL* s = x.session.get();
    int r = 1;
    ERR_clear_error();
    do {
      std::size_t got = 0;
      r = SSL_read_ex(s, to + n, room - n, &got);
      n += got;
    } while (r == 1 && n < room && SSL_has_pending(s) == 1);
    if (n == 0) return nothing(x, r);
    ERR_clear_error();
    return {.did = Did::Some};
  }
#endif
};

struct Send {
  const std::uint8_t* from = nullptr;
  std::size_t n = 0;
  std::size_t put = 0;
  Got operator()(Socket s) {
    const auto got = send_some(s, from, n);
    if (got < 0) return failed();
    put = static_cast<std::size_t>(got);
    return {.did = Did::Some, .more = put == n};
  }
#ifdef BZ_TLS
  // It takes records of what is to be sent while the socket takes what they become.
  Got over(Tls& x) {
    Got g;
    while (put < n) {
      if (!post(x.slot, x)) {
        g = {.what = For::Out};
        break;
      }
      if (x.broken) {
        g = {.did = Did::Failed, .why = NetError_::Closed_};
        break;
      }
      std::size_t took = 0;
      ERR_clear_error();
      const std::size_t ask = std::min(n - put, std::size_t{4} << 14U);
      const int r = SSL_write_ex(x.session.get(), from + put, ask, &took);
      if (r != 1) {
        g = nothing(x, r);
        break;
      }
      put += took;
    }
    if (put == 0) return g;
    return {.did = Did::Some};
  }
#endif
};

// Peek only sees whether a read or an accept would do something.
struct Peek {
  Got operator()(Socket s) const {
    const int got = await(s, POLLIN, 0);
    if (got < 0) return failed();
    return {.did = got > 0 ? Did::Some : Did::Nothing, .more = true};
  }
#ifdef BZ_TLS
  static Got over(const Tls& x) {
    char c = 0;
    std::size_t got = 0;
    ERR_clear_error();
    const int r = SSL_peek_ex(x.session.get(), &c, 1, &got);
    if (r == 1) return {.did = Did::Some};
    const Got g = nothing(x, r);
    return g.did == Did::Nothing ? g : Got{.did = Did::Some};  // the read says what it is
  }
#endif
};

#ifdef BZ_TLS
// Shake is a handshake, and why it failed.
struct Shake {
  int result = pki::timeout;
  Got operator()(Socket /*s*/) const { return {.did = Did::Failed, .why = NetError_::Failed_}; }
  Got over(const Tls& x) {
    SSL* s = x.session.get();
    ERR_clear_error();
    const int r = SSL_do_handshake(s);
    if (r == 1) {
      result = 0;
      return {.did = Did::Some};
    }
    const Got g = nothing(x, r);
    if (g.did == Did::Nothing) return g;
    const long why = SSL_get_verify_result(s);
    result = why == X509_V_OK && g.why == NetError_::Closed_ ? pki::closed : pki::verdict(why);
    return {.did = Did::Failed, .why = g.why};
  }
};

// pull is OpenSSL's read of the socket, for a read or for a write: so the mark is
// kept here. It is attempt for a slot that may be closed, as the goodbye reads too. The
// caller holds the session.
inline int pull(BIO* b, char* p, std::size_t n, std::size_t* got) {
  BIO_clear_retry_flags(b);
  const auto& x = *static_cast<const Tls*>(BIO_get_data(b));
  Slot& sl = at(x.slot);
  Recv call{.to = reinterpret_cast<std::uint8_t*>(p), .room = std::min(n, most_out)};
  for (;;) {
    Mark was = Mark::Try;
    Socket s{};
    {
      const std::scoped_lock g(sl.m);
      if (sl.in.dry()) {
        BIO_set_retry_read(b);
        return 0;
      }
      was = sl.in.ask();
      s = sl.s;
    }
    BZ_POINT("pull");
    const Got found = call(s);
    BZ_POINT("pulled");
    const std::scoped_lock g(sl.m);
    called_l(sl, sl.in, was, found);
    if (found.did == Did::Again) continue;
    if (found.did == Did::Nothing) {
      if (sl.in.mark != Mark::Dry) continue;  // something came meanwhile
      BIO_set_retry_read(b);
    }
    if (found.did == Did::End) BIO_set_flags(b, BIO_FLAGS_IN_EOF);
    if (found.did != Did::Some) return 0;
    *got = call.n;
    return 1;
  }
}

inline int bio_write(BIO* b, const char* p, std::size_t n, std::size_t* put) {
  auto& out = static_cast<Tls*>(BIO_get_data(b))->out;
  const auto* from = reinterpret_cast<const unsigned char*>(p);
  out.insert(out.end(), from, from + n);
  *put = n;
  return 1;
}

inline long bio_ctrl(BIO* /*b*/, int what, long /*n*/, void* /*p*/) {
  return what == BIO_CTRL_FLUSH ? 1 : 0;
}

inline const BIO_METHOD* method() {
  static const BIO_METHOD* const made = [] {
    BIO_METHOD* m = BIO_meth_new(BIO_get_new_index() + BIO_TYPE_SOURCE_SINK, "blaise socket");
    if (m != nullptr) {
      BIO_meth_set_write_ex(m, bio_write);
      BIO_meth_set_read_ex(m, pull);
      BIO_meth_set_ctrl(m, bio_ctrl);
    }
    return m;
  }();
  return made;
}

// session makes the session of the connection in slot i; null when it cannot.
inline std::unique_ptr<Tls> session(std::uint32_t i, SSL_CTX* c, bool server) {
  auto x = std::make_unique<Tls>();
  x->slot = i;
  x->session.reset(SSL_new(c));
  BIO* b = method() != nullptr ? BIO_new(method()) : nullptr;
  if (!x->session || b == nullptr) {
    BIO_free(b);
    ERR_clear_error();
    return nullptr;
  }
  SSL* s = x->session.get();
  BIO_set_data(b, x.get());
  BIO_set_init(b, 1);
  SSL_set_bio(s, b, b);
  SSL_set_read_ahead(s, 1);                   // one read of the socket for a record, not two
  SSL_set_mode(s, SSL_MODE_RELEASE_BUFFERS);  // 34 KiB less for one that waits
  if (server)
    SSL_set_accept_state(s);
  else
    SSL_set_connect_state(s);
  return x;
}
#endif

struct Accept {
  std::uint32_t listener = 0;
  Conn_ c{};
  Got operator()(Socket s) {
    Place to(listener);
    if (to.i == none) return {.did = Did::Nothing, .why = NetError_::Full_};
    to.s = ::accept(s, nullptr, nullptr);
    if (bad_socket(to.s)) {
      Got g = failed();
      // One that gave up while it waited is no reason to stop.
      if (g.why == NetError_::Closed_) g = {.did = Did::Again};
#ifndef _WIN32
      // The system has no more of them. It is as with the slots: the connection
      // goes on waiting, and to try again at once would be of no use.
      const int e = errno;
      if (e == EMFILE || e == ENFILE || e == ENOBUFS || e == ENOMEM)
        g = {.did = Did::Nothing, .why = NetError_::Full_};
#endif
      return g;
    }
    if (!prepare(to.s, true)) return {.did = Did::Again};  // it is gone already
#ifdef BZ_TLS
    tls::Context context;  // what a later serve puts in its place frees it not
    {
      Slot& ls = at(listener);
      const std::scoped_lock g(ls.m);
      if (ls.context && SSL_CTX_up_ref(ls.context.get()) == 1) context.reset(ls.context.get());
    }
    if (context) {
      auto x = session(to.i, context.get(), true);
      if (!x) return {.did = Did::Failed, .why = NetError_::Failed_};
      const std::scoped_lock g(at(to.i).m);
      at(to.i).tls = std::move(x);
    }
#endif
    c = to.fill<Conn_>();
    return {.did = Did::Some, .more = true};
  }
};

// Connected sees how a connect that was begun came out.
struct Connected {
  Got operator()(Socket s) const {
    const int got = await(s, POLLOUT, 0);
    if (got < 0) return failed();  // a signal: SO_ERROR would say that all is well
    if (got == 0) return {};
    int e = 0;
    socklen_t len = sizeof e;
    if (::getsockopt(s, SOL_SOCKET, SO_ERROR, reinterpret_cast<char*>(&e), &len) != 0)
      return {.did = Did::Failed, .why = NetError_::Failed_};
    if (e != 0) {
#ifdef _WIN32
      WSASetLastError(e);
#else
      errno = e;
#endif
      const NetError_ why = net::why();
      return {.did = Did::Failed, .why = why == NetError_::Wait_ ? NetError_::Failed_ : why};
    }
    return {.did = Did::Some, .more = true};
  }
};

// ------------------------------------------------ what a program calls

// waiting is how many connections stand before accept has taken them. One more is not
// answered, and tries again a second later. The system may allow fewer.
inline constexpr int waiting = 4096;

inline Res<Listener_, NetError_> listen(std::uint16_t port, std::string_view address = "0.0.0.0") {
  sockaddr_in addr{};
  if (!sock::address(address, port, addr)) return Fail<NetError_>{NetError_::Invalid_};
  if (!started()) return Fail<NetError_>{NetError_::Failed_};
  Place to;
  if (to.i == none) return Fail<NetError_>{NetError_::Full_};
  to.s = ::socket(AF_INET, SOCK_STREAM, 0);
  if (bad_socket(to.s)) return Fail<NetError_>{NetError_::Failed_};
#ifndef _WIN32
  // The port can be taken again as soon as the program ends. (On Windows
  // the option of this name lets another program take it while in use.)
  const int one = 1;
  ::setsockopt(to.s, SOL_SOCKET, SO_REUSEADDR, &one, sizeof one);
#endif
  if (::bind(to.s, reinterpret_cast<const sockaddr*>(&addr), sizeof addr) != 0 ||
      ::listen(to.s, waiting) != 0 || !prepare(to.s, false)) {
    const NetError_ e = net::why();
    const bool told = e != NetError_::Wait_ && e != NetError_::Closed_;
    return Fail<NetError_>{told ? e : NetError_::Failed_};
  }
  return Res<Listener_, NetError_>::okv(to.fill<Listener_>());
}

inline Res<std::uint16_t, NetError_> port(Listener_ lis) {
  const Named of(lis);
  if (of.sl == nullptr) return Fail<NetError_>{NetError_::Stale_};
  sockaddr_in addr{};
  SockLen len = sizeof addr;
  if (::getsockname(of.sl->s, reinterpret_cast<sockaddr*>(&addr), &len) != 0)
    return Fail<NetError_>{NetError_::Failed_};
  return Res<std::uint16_t, NetError_>::okv(ntohs(addr.sin_port));
}

template <class IdT>
Res<Unit, NetError_> close_(IdT id) {
  std::array<Ticket, 2> up;
  bool busy = false;
  {
    const Named of(id);
    if (of.sl == nullptr) return Fail<NetError_>{NetError_::Stale_};
    Slot& sl = *of.sl;
    sl.expire();
    sl.kind = Kind::Shut;
    up = {std::exchange(sl.in.who, {}), std::exchange(sl.out.who, {})};
    busy = sl.at_it();
  }
  BZ_POINT("closed");
  wake(up.data(), up.size());
  if (!busy) finish(id.slot);
  return Res<Unit, NetError_>::okv(Unit{});
}
inline Res<Unit, NetError_> close(Listener_ lis) { return close_(lis); }
inline Res<Unit, NetError_> close(Conn_ c) { return close_(c); }
template <class IdT>
void drop(IdT id) {
  (void)close_(id);
}

struct Connecting : Step<Connected> {
  Conn_ c{};

  Connecting() = default;
  Connecting(std::string_view address, std::uint16_t port) {
    op.why = start(address, port);
    if (op.why != NetError_::Wait_) return;
    op = Op(c, true);
    over = !begin(op);
  }
  Res<Conn_, NetError_> end() {
    if (done()) return Res<Conn_, NetError_>::okv(c);
    if (c.gen != 0) drop(c);
    return Fail<NetError_>{op.why};
  }

 private:
  // start has the system begin; Wait when it did.
  NetError_ start(std::string_view address, std::uint16_t port) {
    sockaddr_in addr{};
    if (!sock::address(address, port, addr)) return NetError_::Invalid_;
    if (!started()) return NetError_::Failed_;
    Place to;
    if (to.i == none) return NetError_::Full_;
    to.s = ::socket(AF_INET, SOCK_STREAM, 0);
    if (bad_socket(to.s) || !prepare(to.s, true)) return NetError_::Failed_;
    if (::connect(to.s, reinterpret_cast<const sockaddr*>(&addr), sizeof addr) != 0) {
#ifdef _WIN32
      const bool begun = WSAGetLastError() == WSAEWOULDBLOCK;
#else
      const bool begun = errno == EINPROGRESS || errno == EINTR;
#endif
      if (!begun) {
        const NetError_ e = net::why();
        return e == NetError_::Wait_ ? NetError_::Failed_ : e;
      }
    }
    c = to.fill<Conn_>();
    return NetError_::Wait_;
  }
};

// connect waits an hour when it is given no deadline: the system gives up before.
inline Res<Conn_, NetError_> connect(std::string_view address, std::uint16_t port,
                                     Within w = {3600000}) {
  return go(Connecting(address, port), w);
}

// accept takes a connection that is waiting on lis. With no slot free it waits for
// one too, and is Full when none came; the connection goes on waiting.
struct Accepting : Step<Accept> {
  Accepting() = default;
  explicit Accepting(Listener_ lis) : Step(Op(lis), {.listener = lis.slot}) {}
  Res<Conn_, NetError_> end() {
    if (done()) return Res<Conn_, NetError_>::okv(call.c);
    return Fail<NetError_>{op.why};
  }
};
inline Res<Conn_, NetError_> accept(Listener_ lis, Within w = {}) { return go(Accepting(lis), w); }

// Knock is Peek for a listener, whose accept needs a free slot too.
struct Knock {
  std::uint32_t listener = 0;
  Got operator()(Socket s) const {
    const Got g = Peek{}(s);
    if (g.did != Did::Some) return g;
    if (Place(listener).i == none) return {.did = Did::Nothing, .why = NetError_::Full_};
    return g;
  }
};

// Ready is an arm of a select that waits for a socket (spec 13.5): the select reads
// from it, as far as others see, until it goes on with an arm. A socket that a read
// would fail at is ready: the read says why.
struct Ready {
  Op op;

  Ready() = default;
  template <class IdT>
  explicit Ready(IdT id) : op(id) {
    begin(op);
  }

  bool is() {
    if (!op.on) return true;
    Peek peek;
    Knock knock{op.slot};
    return (op.kind == Kind::Listener ? attempt(op, knock) : attempt(op, peek)) != Did::Nothing;
  }
  void done() {
    if (!op.on) return;
    end(op);
    if (op.kind == Kind::Listener)
      feed();  // it may have been told of a free slot, and take another arm
  }
};

// arm_all has t woken when one of n may be ready. False: one may be already.
inline bool arm_all(Ready* r, std::size_t n, const Ticket& t) {
  for (std::size_t i = 0; i < n; ++i) {
    const Did did = arm(r[i].op, t);
    if (did == Did::Failed) r[i].done();
    if (did != Did::Nothing) return false;
  }
  return true;
}
inline void disarm_all(Ready* r, std::size_t n) {
  for (std::size_t i = 0; i < n; ++i) disarm(r[i].op);
}
inline void done_all(Ready* r, std::size_t n) {
  for (std::size_t i = 0; i < n; ++i) r[i].done();
}

// wait is task::wait for a select that waits for m sockets too.
inline bool wait(Sleeper& s, task::Node* nodes, std::size_t n, Ready* r, std::size_t m,
                 clock::time_point dl) {
  if (clock::now() >= dl) return false;
  const Ticket t = open(s);
  if (arm_all(r, m, t))
    task::list(t, nodes, n);
  else
    close(t);
  sleep(s, t, dl);
  disarm_all(r, m);
  s.by = task::unlist(nodes, n);
  return true;
}

// read appends what has arrived to into, as much as there is room for, and gives
// the number of bytes: 0 only when into is full.
template <class S, std::size_t N>
struct Reading : Step<Recv> {
  List<std::uint8_t, N>* into = nullptr;

  Reading() = default;
  Reading(Conn_ c, List<std::uint8_t, N>& b)
      : Step(Op(c), {.to = reinterpret_cast<std::uint8_t*>(b.data) + b.len, .room = N - b.len}),
        into(&b) {
    if (over || call.room != 0) return;
    over = true;
    did = Did::Some;
  }
  Res<S, NetError_> end() {
    if (!done()) return Fail<NetError_>{op.why};
    into->len += call.n;
    return Res<S, NetError_>::okv(static_cast<S>(call.n));
  }
};
template <class S, std::size_t N>
Res<S, NetError_> read(Conn_ c, List<std::uint8_t, N>& into, Within w = {}) {
  return go(Reading<S, N>(c, into), w);
}

// write sends what the system takes of the bytes and gives how many. It waits only
// while it takes none.
template <class S>
struct Writing : Step<Send> {
  Writing() = default;
  Writing(Conn_ c, const std::uint8_t* p, std::size_t n) : Step(Op(c, true), {.from = p, .n = n}) {
    if (over || n != 0) return;
    over = true;
    did = Did::Some;
  }
  template <class B>
  Writing(Conn_ c, const B& bytes) : Writing(c, bytes.data, bytes.len) {}
  // The same for bytes[lo..hi], with no copy.
  template <class B>
  Writing(Conn_ c, const B& bytes, std::size_t lo, std::size_t hi)
      : Writing(c, bytes.data + std::min({lo, hi, static_cast<std::size_t>(bytes.len)}),
                std::min(hi, static_cast<std::size_t>(bytes.len)) -
                    std::min({lo, hi, static_cast<std::size_t>(bytes.len)})) {}
  Res<S, NetError_> end() {
    if (!done()) return Fail<NetError_>{op.why};
    return Res<S, NetError_>::okv(static_cast<S>(call.put));
  }
};
template <class S, class B>
Res<S, NetError_> write(Conn_ c, const B& bytes, Within w = {}) {
  return go(Writing<S>(c, bytes), w);
}
template <class S, class B>
Res<S, NetError_> write(Conn_ c, const B& bytes, std::size_t lo, std::size_t hi, Within w = {}) {
  return go(Writing<S>(c, bytes, lo, hi), w);
}

#ifdef BZ_TLS
// std.crypto.tls.
namespace tls {

inline int serve(Listener_ lis, pki::Bytes chain, std::size_t chain_n, pki::Bytes key,
                 std::size_t key_n) {
  Context c;  // and then the one before, freed once the lock is not held
  if (const int e = server(c, chain, chain_n, key, key_n); e != 0) return e;
  const Named of(lis);
  if (of.sl == nullptr) return pki::stale;
  std::swap(of.sl->context, c);
  return 0;
}

// Start is a tls.connect. Nobody else may use the connection meanwhile.
struct Start : Step<Shake> {
  Op out;
  bool made = false;

  Start() = default;
  Start(Conn_ conn, const char* host, pki::Bytes roots, std::size_t roots_n) {
    call.result = made_by(conn, host, roots, roots_n);
    ERR_clear_error();
    over = call.result != 0;
    if (over)
      leave();
    else
      call.result = pki::timeout;
  }

  // call_ is for the function of the contract, which a light task calls twice: to begin,
  // and when the wait is over, for what it gives.
  int call_(Conn_ conn, const char* host, pki::Bytes roots, std::size_t roots_n,
            std::uint32_t /*within*/) {
    if (made) return end();
    *this = Start(conn, host, roots, roots_n);
    made = true;
    return 0;
  }

  int end() {
    if (over) return call.result;
    if (did == Did::Failed && call.result == pki::timeout) {
      call.result = op.why == NetError_::Stale_ ? pki::stale : pki::failed;
      if (op.why == NetError_::Closed_) call.result = pki::closed;
    }
    over = true;
    leave();
    return call.result;
  }

 private:
  static int refused(const Op& o) { return o.why == NetError_::Stale_ ? pki::stale : pki::failed; }
  void leave() {
    sock::end(out);
    sock::end(op);
  }
  int made_by(Conn_ conn, const char* host, pki::Bytes roots, std::size_t roots_n) {
    if (host[0] == 0) return pki::wrong_name;
    op = Op(conn);
    out = Op(conn, true);
    if (!begin(op)) return refused(op);
    if (!begin(out)) return refused(out);
    if (speaks(op) != nullptr) return pki::failed;
    const Context c = client(roots, roots_n);
    auto x = c ? session(conn.slot, c.get(), false) : nullptr;
    if (!x || !name(x->session.get(), host)) return pki::malformed;
    const std::scoped_lock g(at(conn.slot).m);
    at(conn.slot).tls = std::move(x);
    return 0;
  }
};

// connect starts TLS on a connection and waits until both sides agree.
inline int connect(Conn_ conn, const char* host, pki::Bytes roots, std::size_t roots_n,
                   std::uint32_t within) {
  return go(Start(conn, host, roots, roots_n), {within});
}

// version is 12 or 13, or 0 when TLS has not started.
inline int version(Conn_ conn) {
  Slot* sl = nullptr;
  Tls* x = nullptr;
  {
    const Named of(conn);
    if (of.sl == nullptr) return pki::stale;
    sl = of.sl;
    x = sl->tls.get();
    if (x == nullptr) return 0;
    ++sl->users;
  }
  int is = 0;
  {
    const std::scoped_lock g(x->m);
    if (SSL_is_init_finished(x->session.get()) == 1)
      is = SSL_version(x->session.get()) == TLS1_3_VERSION ? 13 : 12;
  }
  bool last = false;
  {
    const std::scoped_lock g(sl->m);
    last = leave_l(*sl);
  }
  if (last) finish(conn.slot);
  return is;
}

}  // namespace tls
#endif

}  // namespace sock
#endif

#if defined(BZ_SOCK) && defined(BZ_LIGHT)
namespace light {

// socket is the wait of a light task for a call of a socket, and is run again each time
// the task goes on. True: the call is over, and is to be ended.
template <class F>
bool socket(Frame* f, sock::Step<F>& s) {
  if (s.over) return true;
  Head* h = f->task;
  bool last = s.op.armed && late(f);  // the time is up: it looks once more
  settle(h);
  sock::disarm(s.op);
  if (!last && tired(f)) return false;
  for (;;) {
    s.did = sock::attempt(s.op, s.call);
    if (s.did != sock::Did::Nothing || last) return true;
    last = time_up(h);
    if (last) continue;
    const task::Ticket t = ticket(f);
    const sock::Did a = sock::arm(s.op, t);
    if (a == sock::Did::Nothing) {
      aside(f, t, h->dl);
      return false;
    }
    task::close(t);
    if (a == sock::Did::Failed) {
      s.did = a;
      return true;
    }
  }
}

// park is that of a select that waits for m sockets too. After it come settle and
// disarm_all.
inline bool park(Frame* f, task::Node* nodes, std::size_t n, sock::Ready* r, std::size_t m) {
  Head* h = f->task;
  if (time_up(h)) return false;
  h->nodes = nodes;
  h->sockets = true;
  const task::Ticket t = ticket(f);
  const bool all = sock::arm_all(r, m, t);
  if (!all) task::close(t);
  aside(f, t, h->dl, n);
  if (all) task::list(t, nodes, n);
  return true;
}

}  // namespace light
#endif

#ifdef BZ_TLS
namespace tls = sock::tls;  // what std.crypto.tls calls
#endif
