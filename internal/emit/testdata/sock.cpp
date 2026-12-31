// The sockets that wait, under the orders of docs/light-network.md that a race
// seldom shows, forced, and under random delays: `sock forced NAME`, `sock list`,
// `sock stress SEED SESSIONS`. sock_test.go builds and runs it. The workers are the
// scheduler's. Who reads or writes is a thread, and in the orders that say so a light
// task. Built with BZ_TLS it has the orders of the sockets that speak TLS in their place.
#define BZ_NET 1
#define BZ_SOCK 1
#define BZ_TASKS 1
#define BZ_LIGHT 1
#define BZ_POINTS 1
#define BZ_SOCK_OWN 1
#define BZ_NET_MAX 64
#ifndef BZ_TEST
#define BZ_TEST 1
#endif
#ifdef BZ_TLS
#include <sys/ioctl.h>
#endif
#include <cstring>
#include <memory>
#include <string>

#ifndef _WIN32
#include <poll.h>

#include <atomic>
#include <cerrno>
// The runtime calls this poll, so that a signal can cut short the next one that asks,
// with no wait, if a socket takes bytes.
static std::atomic<bool> cut = false;
static int cut_poll(pollfd* p, nfds_t n, int ms) {
  if (n == 1 && ms == 0 && p->events == POLLOUT && cut.exchange(false)) {
    errno = EINTR;
    return -1;
  }
  return ::poll(p, n, ms);
}
#define poll(p, n, ms) cut_poll(p, n, ms)
#endif
#include "blaise.hpp"
#undef poll
#ifdef _WIN32  // windows.h has these from the days of 16 bits
#undef near
#undef far
#endif

namespace {

using namespace std::chrono_literals;
using bz::Conn_;
using bz::Listener_;
using bz::NetError_;
namespace sock = bz::sock;
namespace light = bz::light;
namespace task = bz::task;
using Clock = std::chrono::steady_clock;
using Bytes = bz::List<std::uint8_t, 4096>;

constexpr std::size_t stack = 262144;
constexpr std::uint32_t long_ms = 8000;  // no wait takes that long unless a wake is lost

void check(bool ok, const char* what) {
  if (ok) return;
  std::fprintf(stderr, "FAILED: %s\n", what);
  std::fflush(stderr);
  std::_Exit(1);
}

template <class F>
void await(F done, const char* what, std::chrono::seconds most = 8s) {
  const auto end = Clock::now() + most;
  while (!done()) {
    check(Clock::now() < end, what);
    std::this_thread::sleep_for(20us);
  }
}

// ---------------------------------------------------------------- points

// Gate stops the first thread that comes to a point until it is opened.
struct Gate {
  std::atomic<const char*> at = nullptr;
  std::atomic<bool> here = false;
  std::atomic<bool> open = false;

  void set(const char* name) {
    here = false;
    open = false;
    at = name;
  }
  void arrived() {
    await([this] { return here.load(); }, "nobody came to the gate");
  }
  void pass(const char* name) {
    const char* want = at.load();
    if (want == nullptr || std::strcmp(want, name) != 0) return;
    if (!at.compare_exchange_strong(want, nullptr)) return;
    here = true;
    await([this] { return open.load(); }, "a gate was never opened");
  }
};
Gate gates[2];
Gate& gate = gates[0];
std::atomic<std::uint64_t> seed = 0;

std::uint64_t next(std::uint64_t& x) {
  x ^= x << 13;
  x ^= x >> 7;
  x ^= x << 17;
  return x;
}

}  // namespace

void bz_point(const char* name) {
  for (Gate& g : gates) g.pass(name);
  const std::uint64_t s = seed.load(std::memory_order_relaxed);
  if (s == 0) return;
  static std::atomic<std::uint64_t> threads = 0;
  thread_local std::uint64_t x = s * 0x9E3779B97F4A7C15U + ++threads * 0xD1B54A32D192ED03U;
  switch (next(x) % 32) {
    case 0: std::this_thread::sleep_for(std::chrono::microseconds(x >> 57)); break;
    case 1:
    case 2:
    case 3: std::this_thread::yield(); break;
    default: break;
  }
}

namespace {

// ---------------------------------------------------------------- workers

// While paused, nobody asks a source or sleeps in one, but for the test itself.
std::atomic<bool> paused = false;
std::atomic<int> within = 0;  // how many workers are about to

struct Within {
  bool may = false;
  Within() {
    ++within;
    may = !paused.load();
  }
  Within(const Within&) = delete;
  Within& operator=(const Within&) = delete;
  ~Within() { --within; }
};

const light::Elsewhere places{
    .take =
        [](std::uint32_t& k) {
          const Within w;
          return w.may && sock::claim(k);
        },
    .sleep = [](std::uint32_t k, std::uint64_t until) { return sock::sleep(k, until) || paused; },
    .leave = sock::leave,
    .rouse = sock::rouse,
    .look =
        [](bool others) {
          const Within w;
          return w.may && sock::look(others);
        },
    .left_alone =
        [] {
          const Within w;
          if (w.may) sock::left_alone();
        },
};

const char* const nowhere[] = {"?", "?", "?"};

template <class F, class... A>
bz::Task go(A... a) {
  auto t = light::go<F, BZ_LIGHT_MAX, A...>(stack, a...);
  check(t.ok(), "a task could not start");
  return t.val();
}
void join(bz::Task t) { check(task::join(t, 20000).ok(), "a task never ends"); }

std::uint32_t crew() { return light::sched().n; }
std::uint32_t taken() {
  std::uint32_t n = 0;
  for (std::uint32_t k = 0; k < sock::sources().n; ++k)
    n += sock::sources().all[k].taken.load() ? 1 : 0;
  return n;
}
// poke wakes one that sleeps, where it sleeps.
[[maybe_unused]] void poke() { light::rouse(nullptr); }

// Held is a task that keeps its worker until it is let go.
struct Held : light::Frame {
  static inline std::atomic<std::uint32_t> now = 0;  // how many there are
  std::atomic<bool>* free;
  Held(Frame* up, std::atomic<bool>* f) : Frame(up, &run_, nowhere), free(f) {}
  static bool run_(Frame* f) {
    ++now;
    while (!static_cast<Held*>(f)->free->load()) std::this_thread::sleep_for(50us);
    --now;
    return true;
  }
};
struct Hold {
  std::atomic<bool> free = false;
  bz::Task t = go<Held>(&free);
  void end() {
    free = true;
    join(t);
  }
};
// Holds keeps every worker, each with a task of its own.
struct Holds {
  std::vector<std::unique_ptr<Hold>> all;
  Holds() {
    while (all.size() < crew()) all.push_back(std::make_unique<Hold>());
    held(crew());
  }
  static void held(std::uint32_t n) {
    await([n] { return Held::now == n; }, "the workers are not held");
  }
  void let() const {
    for (const auto& h : all) h->free = true;
  }
  void end() const {
    let();
    for (const auto& h : all) join(h->t);
  }
};

std::uint32_t workers() {
  const char* e = std::getenv("BLAISE_WORKERS");
  return e == nullptr ? 2 : static_cast<std::uint32_t>(std::atoi(e));
}

void start(std::uint32_t n, std::uint32_t sources) {
  const std::string is = std::to_string(n);
#ifdef _WIN32
  ::_putenv_s("BLAISE_WORKERS", is.c_str());
#else
  ::setenv("BLAISE_WORKERS", is.c_str(), 1);
#endif
  check(bz::net::started(), "no network");
  check(sock::set_up(sources), "no sources");
  light::sched().elsewhere = &places;
  light::sched().wake_after = 0;
  check(light::start(stack) && crew() == n, "no workers");
}

// quiet waits until all sleep, and one of them in each source.
void quiet() {
  await(
      [] {
        light::Sched& s = light::sched();
        {
          const std::scoped_lock g(s.beds);
          if (s.keeper == nullptr) return false;
        }
        return s.idle == s.n && s.search == 0 && taken() == std::min(s.n.load(), sock::sources().n);
      },
      "the workers do not all sleep");
}

void pause() {
  paused = true;
  await(
      [] {
        for (std::uint32_t k = 0; k < sock::sources().n; ++k)
          if (sock::sources().all[k].taken.load()) sock::rouse(k);
        return within == 0 && taken() == 0;
      },
      "the workers do not leave the sources");
}
// Those that went to bed meanwhile have to wake, to sleep in the sources again.
void resume() {
  paused = false;
  Holds().end();
}

// ---------------------------------------------------------------- the other side

using Line = bz::Socket;

void option(Line s, int level, int name, const void* v, std::size_t n) {
  ::setsockopt(s, level, name, static_cast<const char*>(v), static_cast<socklen_t>(n));
}
#ifdef _WIN32
[[maybe_unused]] constexpr int end_of_ours = SD_SEND;
#else
[[maybe_unused]] constexpr int end_of_ours = SHUT_WR;
#endif
void hang_up(Line s) { bz::close_socket(s); }

Line client(Listener_ l) {
  const Line s = ::socket(AF_INET, SOCK_STREAM, 0);
  sockaddr_in a{};
  a.sin_family = AF_INET;
  a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
  a.sin_port = htons(sock::port(l).val());
  check(::connect(s, reinterpret_cast<sockaddr*>(&a), sizeof a) == 0, "a client cannot connect");
  const int one = 1;
  option(s, IPPROTO_TCP, TCP_NODELAY, &one, sizeof one);
#ifdef SO_NOSIGPIPE
  option(s, SOL_SOCKET, SO_NOSIGPIPE, &one, sizeof one);
#endif
#ifdef _WIN32
  const DWORD most = 20000;
#else
  const timeval most{.tv_sec = 20, .tv_usec = 0};
#endif
  option(s, SOL_SOCKET, SO_RCVTIMEO, &most, sizeof most);
  return s;
}
void say(Line s, char c) {
  check(sock::send_some(s, reinterpret_cast<unsigned char*>(&c), 1) == 1, "a client cannot send");
}

sock::Slot& slot(Conn_ c) { return sock::at(c.slot); }
[[maybe_unused]] sock::Mark mark(Conn_ c) {
  const std::scoped_lock g(slot(c).m);
  return slot(c).in.mark;
}
bool waits(Conn_ c) {
  const std::scoped_lock g(slot(c).m);
  return slot(c).in.who.w != nullptr;
}

// told waits until an event has come though nobody waits, which poll does not give.
[[maybe_unused]] void told(Conn_ c, sock::Mark m) {
#ifdef BZ_NET_POLL
  (void)c, (void)m;
  std::this_thread::sleep_for(5ms);
#else
  await([&] { return mark(c) == m; }, "no event");
#endif
}

struct Read {
  bz::Res<std::uint32_t, NetError_> r;
  Bytes b{};
  Clock::duration took{};
};
Read read(Conn_ c, std::uint32_t ms) {
  Read x;
  const auto from = Clock::now();
  x.r = sock::read<std::uint32_t>(c, x.b, {ms});
  x.took = Clock::now() - from;
  return x;
}

bool as_light = false;  // a light task reads and writes, and not a thread

// Reads is read by a light task.
struct Reads : light::Frame {
  Conn_ c;
  std::uint32_t ms;
  Read* to;
  Clock::time_point from;
  sock::Reading<std::uint32_t, 4096> st;
  Reads(Frame* up, Conn_ a, std::uint32_t m, Read* x)
      : Frame(up, &run_, nowhere), c(a), ms(m), to(x) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Reads*>(f);
    if (h->s == 0) {
      light::until(h, h->ms);
      h->from = Clock::now();
      h->st = sock::Reading<std::uint32_t, 4096>(h->c, h->to->b);
      h->s = 1;
    }
    if (!light::socket(h, h->st)) return false;
    h->to->r = h->st.end();
    h->to->took = Clock::now() - h->from;
    return true;
  }
};

// Reader reads on a thread of its own, or in a light task.
struct Reader {
  Read got;
  bz::Task task{};
  std::thread t;
  Reader(Conn_ c, std::uint32_t ms) {
    if (as_light)
      task = go<Reads>(c, ms, &got);
    else
      t = std::thread([this, c, ms] { got = read(c, ms); });
  }
  Read& end() {
    if (as_light)
      join(task);
    else
      t.join();
    return got;
  }
};

// Picks is a select on one channel and one socket. It tells which came first: 1 the
// channel, 2 the socket, 3 the time is up.
using Numbers = bz::Chan<std::uint32_t, 1>;
Numbers numbers() { return task::make<std::uint32_t, 1>().val(); }
[[maybe_unused]] bool tell(Numbers a) {
  std::uint32_t n = 7;
  return task::send(a, n, long_ms).ok();
}
template <class S>
struct Picks : light::Frame {
  Numbers a;
  S c;
  std::uint32_t ms;
  std::atomic<int>* arm;
  std::array<task::Node, 1> ws;
  std::array<sock::Ready, 1> rs;
  Picks(Frame* up, Numbers x, S s, std::uint32_t m, std::atomic<int>* to)
      : Frame(up, &run_, nowhere), a(x), c(s), ms(m), arm(to) {}
  static int found(Numbers a, sock::Ready& r) { return task::take(a) ? 1 : r.is() ? 2 : 0; }
  static bool run_(Frame* f) {
    auto* h = static_cast<Picks*>(f);
    if (h->s == 0) {
      h->ws = task::nodes(task::want(h->a, task::items));
      h->rs = {sock::Ready(h->c)};
      light::until(h, h->ms);
      h->s = 1;
    }
    light::settle(h->task);
    sock::disarm_all(h->rs.data(), 1);
    int n = found(h->a, h->rs[0]);
    if (n != 0)
      task::took(*h->task);
    else if (light::park(h, h->ws.data(), 1, h->rs.data(), 1))
      return false;
    else
      n = 3;
    sock::done_all(h->rs.data(), 1);
    *h->arm = n;
    return true;
  }
};
template <class S>
int pick(Numbers a, S c, std::uint32_t ms) {
  auto ws = task::nodes(task::want(a, task::items));
  std::array<sock::Ready, 1> rs = {sock::Ready(c)};
  auto& me = task::sleeper();
  const auto dl = task::deadline(ms);
  int n = 0;
  while ((n = Picks<S>::found(a, rs[0])) == 0)
    if (!sock::wait(me, ws.data(), 1, rs.data(), 1, dl)) {
      n = 3;
      break;
    }
  if (n != 3) task::took(me);
  sock::done_all(rs.data(), 1);
  return n;
}
// ready waits until a select would take c.
bool ready(Conn_ c, std::uint32_t ms) {
  std::array<sock::Ready, 1> r = {sock::Ready(c)};
  const auto dl = task::deadline(ms);
  bool is = false;
  while (!(is = r[0].is()) && sock::wait(task::sleeper(), nullptr, 0, r.data(), 1, dl)) {
  }
  sock::done_all(r.data(), 1);
  return is;
}
struct Picker {
  std::atomic<int> arm = 0;
  bz::Task task{};
  std::thread t;
  template <class S>
  Picker(Numbers a, S c, std::uint32_t ms) {
    if (as_light)
      task = go<Picks<S>>(a, c, ms, &arm);
    else
      t = std::thread([this, a, c, ms] { arm = pick(a, c, ms); });
  }
  int end() {
    if (as_light)
      join(task);
    else
      t.join();
    return arm;
  }
};

void got(const Read& x, char c, const char* what) {
  check(x.r.ok() && x.b.len == 1 && x.b.data[0] == static_cast<std::uint8_t>(c), what);
  check(x.took < 6s, "a read waited for its deadline");
}
void fails(const Read& x, NetError_ e, const char* what) {
  check(!x.r.ok() && x.r.e == e, what);
  check(x.took < 6s, "a read waited for its deadline");
}

// ends_soon: the other side sees the end, and not only when something else happens.
[[maybe_unused]] void ends_soon(Line far) {
  const auto from = Clock::now();
  char c = 0;
  check(::recv(far, &c, 1, 0) == 0, "no end comes");
  check(Clock::now() - from < 2s, "the end comes late");
  hang_up(far);
}

struct Pair {
  Line far{};
  Conn_ near{};
};
Listener_ here() { return sock::listen(0, "127.0.0.1").val(); }
Pair join(Listener_ l) {
  Pair p{.far = client(l)};
  auto c = sock::accept(l, {long_ms});
  check(c.ok(), "no accept");
  p.near = c.val();
  return p;
}
// accepted is for when a worker is held, which may be the one that would tell of
// the connection: it asks the system each time.
[[maybe_unused]] Conn_ accepted(Listener_ l) {
  bz::Res<Conn_, NetError_> c;
  await(
      [&] {
        {
          const std::scoped_lock g(sock::at(l.slot).m);
          sock::at(l.slot).in.mark = sock::Mark::Try;
        }
        c = sock::accept(l);
        return c.ok();
      },
      "no accept");
  return c.val();
}
// known has the socket registered, by a read that waits.
[[maybe_unused]] void known(const Pair& p) {
  Reader r(p.near, long_ms);
  await([&] { return waits(p.near); }, "a read does not wait");
  say(p.far, 'k');
  got(r.end(), 'k', "the first read");
}

// all_free: every slot is given back, once.
void all_free() {
  await(
      [] {
        const std::scoped_lock g(sock::table().m);
        std::uint32_t n = 0;
        for (std::uint32_t i = sock::table().free; i != 0; i = sock::at(i - 1).next)
          check(++n <= sock::table().fresh.load(), "a slot is free twice");
        return n == sock::table().fresh.load();
      },
      "a slot is never free again");
}

[[maybe_unused]] void leave(const Pair& p) {
  hang_up(p.far);
  sock::drop(p.near);
}

// ---------------------------------------------------------------- forced orders

void all_free_but(Listener_ l);

struct Order {
  const char* name;
  void (*run)(Listener_ l);
  std::uint32_t light = 0;  // it is run with light tasks too, on so many workers or more
};
constexpr const char* lightly = ", in a light task";

#ifdef BZ_TLS
#include "sock_tls.inc"
#else
const Order orders[] = {
    {"R1 the event comes after the call and before the ticket",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("arm");
       Reader r(p.near, long_ms);
       gate.arrived();
       say(p.far, 'a');
       told(p.near, sock::Mark::Try);
       gate.open = true;
       got(r.end(), 'a', "R1");
       leave(p);
     },
     1},
    {"R1 the event comes during the call",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       {
         const std::scoped_lock g(
             slot(p.near).m);  // as after a read that took all there was room for
         slot(p.near).in.mark = sock::Mark::Try;
       }
       gate.set("called");
       Reader r(p.near, long_ms);
       gate.arrived();
       say(p.far, 'a');
       told(p.near, sock::Mark::Try);
       gate.open = true;
       got(r.end(), 'a', "R1");
       leave(p);
     },
     1},
    {"R1 bytes come before the socket is registered",
     [](Listener_ l) {
       const Pair p = join(l);
       gate.set("arm");
       Reader r(p.near, long_ms);
       gate.arrived();
       say(p.far, 'a');
       gate.open = true;
       got(r.end(), 'a', "R1");
       leave(p);
     },
     1},
    {"R2 the event comes after the ticket and before the sleep",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set(as_light ? "park" : "dozing");
       Reader r(p.near, long_ms);
       gate.arrived();
       say(p.far, 'a');
       await([&] { return !waits(p.near); }, "no event");
       gate.open = true;
       got(r.end(), 'a', "R2");
       leave(p);
     },
     1},
    {"R3 the last bytes and the end in one event",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       quiet();
       pause();
       say(p.far, 'z');
       hang_up(p.far);
       std::this_thread::sleep_for(5ms);
       resume();
       told(p.near, sock::Mark::Over);
       got(read(p.near, long_ms), 'z', "R3: the bytes");
       fails(read(p.near, long_ms), NetError_::Closed_, "R3: the end");
       fails(read(p.near, long_ms), NetError_::Closed_, "R3: the end, again");
       sock::drop(p.near);
     },
     1},
    {"R4 an event of a socket that was closed",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("told");
       Reader r(p.near, long_ms);
       await([&] { return waits(p.near); }, "a read does not wait");
       quiet();  // a worker stopped as it searches would keep the others asleep
       hang_up(p.far);
       gate.arrived();
       check(sock::close(p.near).ok(), "R4: close");
       fails(r.end(), NetError_::Stale_, "R4: the reader");
       const Line far = client(l);
       const Pair q{.far = far, .near = accepted(l)};
       check(q.near.slot == p.near.slot && q.near.gen != p.near.gen, "R4: not the same slot");
       gate.open = true;
       quiet();
       check(mark(q.near) == sock::Mark::Try, "R4: the new one is marked");
       fails(read(q.near, 20), NetError_::Wait_, "R4: the new one");
       known(q);
       leave(q);
     },
     2},
    {"R5 the time is up, and then the event comes",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("overslept");
       Reader r(p.near, 30);
       gate.arrived();
       say(p.far, 'a');
       await([&] { return !waits(p.near); }, "no event");
       gate.open = true;
       got(r.end(), 'a', "R5");
       leave(p);
     }},
    {"R5 the time is up and the wait over, and then the event comes",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("disarm");
       Reader r(p.near, 30);
       gate.arrived();
       say(p.far, 'a');
       await([&] { return !waits(p.near); }, "no event");
       gate.open = true;
       got(r.end(), 'a', "R5");
       leave(p);
     },
     1},
    {"R5 the event has the ticket, and then the time is up",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("claim");
       Reader r(p.near, 500);
       await([&] { return waits(p.near); }, "a read does not wait");
       quiet();
       say(p.far, 'a');
       gate.arrived();
       got(r.end(), 'a', "R5");
       gate.open = true;
       leave(p);
     },
     2},
    {"R6 the ticket of a wait that is over",
     [](Listener_ l) {
       const Pair p = join(l);
       const Pair q = join(l);
       known(p);
       gate.set("wake");
       std::atomic<sock::Sleeper*> who = nullptr;
       Read first;
       Read second;
       std::thread t([&] {
         who = &sock::sleeper();
         first = read(p.near, 300);
         second = read(q.near, long_ms);
       });
       await([&] { return waits(p.near); }, "a read does not wait");
       say(p.far, 'a');
       gate.arrived();
       await([&] { return waits(q.near) && task::how(who.load()->wait) == task::How::Parked; },
             "the second read does not wait");
       gates[1].set("dozing");
       gate.open = true;
       std::this_thread::sleep_for(20ms);
       check(!gates[1].here, "R6: woken by the ticket of another wait");
       gates[1].open = true;
       say(q.far, 'b');
       t.join();
       got(first, 'a', "R6");
       got(second, 'b', "R6");
       leave(p);
       leave(q);
     }},
    {"R7 close while someone waits",
     [](Listener_ l) {
       const Pair p = join(l);
       Reader r(p.near, long_ms);
       await([&] { return waits(p.near); }, "a read does not wait");
       check(sock::close(p.near).ok(), "R7: close");
       fails(r.end(), NetError_::Stale_, "R7");
       hang_up(p.far);
     },
     1},
    {"R8 close while someone is in a call",
     [](Listener_ l) {
       const Pair p = join(l);
       gate.set("call");
       Reader r(p.near, long_ms);
       gate.arrived();
       check(sock::close(p.near).ok(), "R8: close");
       // Any descriptor that was closed is given to one of these.
       Pair more[3];
       for (Pair& q : more) {
         q = Pair{.far = client(l)};
         q.near = sock::accept(l, {long_ms}).val();
         say(q.far, 'n');
       }
       gate.open = true;
       fails(r.end(), NetError_::Stale_, "R8");
       for (const Pair& q : more) {
         got(read(q.near, long_ms), 'n', "R8: bytes of another connection");
         leave(q);
       }
       hang_up(p.far);
     },
     1},
    {"R9 two close at once",
     [](Listener_ l) {
       const Pair p = join(l);
       gate.set("closed");
       std::thread t([&] { check(sock::close(p.near).ok(), "R9: the first"); });
       gate.arrived();
       const auto r = sock::close(p.near);
       check(!r.ok() && r.e == NetError_::Stale_, "R9: the second");
       gate.open = true;
       t.join();
       hang_up(p.far);
     }},
    {"R10 a task is queued while a worker goes to sleep in a source",
     [](Listener_ /*l*/) {
       // All others are held, so that this one has to do it.
       const Holds all;
       gate.set("into");
       all.all[0]->free = true;
       gate.arrived();
       Hold more;
       gate.open = true;
       Holds::held(crew());
       more.end();
       all.end();
     }},
    {"R15 one who only asks finds the wake of a worker that goes to sleep",
     [](Listener_ /*l*/) {
       pause();
       const Holds all;
       gate.set("ask");
       std::thread t([] { sock::ask(0); });
       gate.arrived();
       gates[1].set("into");
       paused = false;
       all.all[0]->free = true;
       gates[1].arrived();
       Hold more;
       gate.open = true;
       t.join();
       gates[1].open = true;
       Holds::held(crew());
       more.end();
       all.end();
     }},
    {"S1 a select woken by its socket leaves the line of its channel",
     [](Listener_ l) {
       const Pair p = join(l);
       const Numbers a = numbers();
       Picker first(a, p.near, long_ms);
       await([&] { return waits(p.near); }, "a select does not wait");
       say(p.far, 'a');
       check(first.end() == 2, "S1: the socket");
       check(task::slot_of(a).lines[0].first == nullptr, "S1: it still stands in line");
       got(read(p.near, 0), 'a', "S1: the byte");
       Picker second(a, p.near, long_ms);
       await([&] { return waits(p.near); }, "a select does not wait");
       check(tell(a) && second.end() == 1, "S1: the channel");
       check(!waits(p.near), "S1: its ticket is still at the socket");
       fails(read(p.near, 0), NetError_::Wait_, "S1: the socket is not free");
       leave(p);
     },
     1},
    {"S2 the event comes after a select looked and before its ticket",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("arm");
       Picker s(numbers(), p.near, long_ms);
       gate.arrived();
       say(p.far, 'a');
       told(p.near, sock::Mark::Try);
       gate.open = true;
       check(s.end() == 2, "S2");
       got(read(p.near, 0), 'a', "S2: the byte");
       leave(p);
     },
     1},
    {"S3 the message comes after a select left its ticket at the socket",
     [](Listener_ l) {
       const Pair p = join(l);
       const Numbers a = numbers();
       gate.set("list");
       Picker s(a, p.near, long_ms);
       gate.arrived();
       check(tell(a), "S3: send");
       gate.open = true;
       check(s.end() == 1, "S3");
       check(!waits(p.near), "S3: its ticket is still at the socket");
       leave(p);
     },
     1},
    {"S4 a close while a select waits",
     [](Listener_ l) {
       const Pair p = join(l);
       Picker s(numbers(), p.near, long_ms);
       await([&] { return waits(p.near); }, "a select does not wait");
       check(sock::close(p.near).ok(), "S4: close");
       check(s.end() == 2, "S4: a closed socket is ready");
       check(Picker(numbers(), p.near, long_ms).end() == 2, "S4: and stays so");
       ends_soon(p.far);
     },
     1},
    {"S5 a select on a listener with no slot free",
     [](Listener_ l) {
       std::vector<Pair> all;
       while (all.size() + 1 < BZ_NET_MAX) all.push_back(join(l));
       const Line far = client(l);
       std::this_thread::sleep_for(5ms);
       check(Picker(numbers(), l, 30).end() == 3, "S5: ready with no slot");
       Picker s(numbers(), l, long_ms);
       await(
           [&] {
             const std::scoped_lock g(sock::at(l.slot).m);
             return sock::at(l.slot).in.who.w != nullptr;
           },
           "a select does not wait");
       leave(all.back());
       all.pop_back();
       check(s.end() == 2, "S5: a slot is free");
       const auto c = sock::accept(l);
       check(c.ok(), "S5: the accept");
       leave({.far = far, .near = c.v});
       for (const Pair& q : all) leave(q);
     },
     1},
    {"a close while a worker sleeps with the socket",
     [](Listener_ l) {
       const Pair p = join(l);
       fails(read(p.near, 20), NetError_::Wait_, "a read with nothing there");
       Reader r(p.near, long_ms);
       await([&] { return waits(p.near); }, "a read does not wait");
       quiet();
       std::this_thread::sleep_for(5ms);
       check(sock::close(p.near).ok(), "close");
       fails(r.end(), NetError_::Stale_, "the reader");
       ends_soon(p.far);
     },
     1},
    {"a close while a worker is about to sleep with the socket",
     [](Listener_ l) {
       const Pair p = join(l);
       Reader r(p.near, long_ms);
       await([&] { return waits(p.near); }, "a read does not wait");
       // The gate comes after that: a worker stopped earlier may be the one the read wakes.
       quiet();
#ifdef BZ_NET_POLL
       gate.set("listed");
#else
       gate.set("into");
#endif
       // Who sleeps with the socket has to come by again.
       await(
           [&] {
             sock::rouse(p.near.slot % sock::sources().n);
             return gate.here.load();
           },
           "nobody goes to sleep in a source");
       check(sock::close(p.near).ok(), "close");
       gate.open = true;
       fails(r.end(), NetError_::Stale_, "the reader");
       ends_soon(p.far);
     },
     1},
    {"a closed listener gives its port back",
     [](Listener_ /*l*/) {
       const Listener_ gone = here();
       const std::uint16_t port = sock::port(gone).val();
       std::thread t(
           [&] { check(sock::accept(gone, {long_ms}).e == NetError_::Stale_, "accept"); });
       await(
           [&] {
             const std::scoped_lock g(sock::at(gone.slot).m);
             return sock::at(gone.slot).in.who.w != nullptr;
           },
           "an accept does not wait");
       quiet();
       std::this_thread::sleep_for(5ms);
       check(sock::close(gone).ok(), "close");
       t.join();
       await(
           [&] {
             const auto again = sock::listen(port, "127.0.0.1");
             if (again.ok()) sock::drop(again.v);
             return again.ok();
           },
           "the port stays taken");
     }},
    {"R11 the only one in the source leaves it and is held",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       const Holds all;
       all.all[0]->free = true;
       await([] { return taken() == 1; }, "nobody sleeps in the source");
       gate.set("told");
       Reader r(p.near, long_ms);
       await([&] { return waits(p.near); }, "a read does not wait");
       say(p.far, 'a');
       gate.arrived();
       Hold more;
       gate.open = true;
       got(r.end(), 'a', "R11");
       Holds::held(crew());
       known(p);  // answered while all are
       check(Held::now == crew(), "R11");
       more.end();
       all.end();
       leave(p);
     }},
    {"R12 no slot is free",
     [](Listener_ l) {
       std::vector<Pair> all;
       while (all.size() + 1 < BZ_NET_MAX) all.push_back(join(l));
       const Line far = client(l);
       std::this_thread::sleep_for(5ms);
       auto c = sock::accept(l);
       check(!c.ok() && c.e == NetError_::Full_, "R12: Full at once");
       const auto from = Clock::now();
       c = sock::accept(l, {30});
       check(!c.ok() && c.e == NetError_::Full_, "R12: Full");
       check(Clock::now() - from >= 30ms, "R12: Full before the time is up");
       leave(all.back());
       all.pop_back();
       await(
           [&] {
             c = sock::accept(l);
             return c.ok() || c.e != NetError_::Full_;
           },
           "R12: a slot is free");
       check(c.ok(), "R12: the connection is forgotten");
       all.push_back({.far = far, .near = c.val()});
       const Line other = client(l);
       std::thread t([&] { c = sock::accept(l, {long_ms}); });
       await(
           [&] {
             const std::scoped_lock g(sock::at(l.slot).m);
             return sock::at(l.slot).in.who.w != nullptr;
           },
           "the accept does not wait");
       leave(all.back());
       all.pop_back();
       t.join();
       check(c.ok() && Clock::now() - from < 6s, "R12: a slot is free");
       say(other, 'a');
       got(read(c.val(), long_ms), 'a', "R12");
       leave({.far = other, .near = c.val()});
       for (const Pair& p : all) leave(p);
     }},
    {"R12 a closed connection gives way",
     [](Listener_ l) {
       std::vector<Pair> all;
       while (all.size() + 1 < BZ_NET_MAX) all.push_back(join(l));
       known(all[0]);
       sock::drop(all[0].near);  // the other side stays: it is kept for two seconds
       const auto from = Clock::now();
       const Pair p = join(l);
       check(Clock::now() - from < 1s, "R12: it does not give way");
       leave(p);
       for (const Pair& q : all) leave(q);
     }},
    {"R12 one that just ends gives way",
     [](Listener_ l) {
       std::vector<Pair> all;
       while (all.size() + 1 < BZ_NET_MAX) all.push_back(join(l));
       known(all[0]);
       const std::uint16_t port = sock::port(l).val();
       sock::drop(all[0].near);
       gate.set("stripped");
       hang_up(all[0].far);
       gate.arrived();
       all.erase(all.begin());
       bz::Res<Conn_, NetError_> c = bz::Fail<NetError_>{NetError_::Failed_};
       std::thread t([&] { c = sock::connect("127.0.0.1", port, {long_ms}); });
       std::this_thread::sleep_for(5ms);
       gate.open = true;
       t.join();
       check(c.ok(), "R12: Full, and a slot was about to be free");
       sock::drop(c.val());
       for (const Pair& p : all) leave(p);
     }},
    {"R13 all go to sleep while one asks the source of another",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       // All are held, so that no source has a sleeper: the first who is free then asks
       // its own. One woken from the source of another may ask none and sleep again.
       const Holds all;
       gate.set("asked");
       all.let();
       gate.arrived();
       gate.open = true;
       all.end();
       quiet();
       known(p);
       leave(p);
     },
     1},
    {"R14 a worker is woken where it slept, and sleeps elsewhere",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       quiet();
       gate.set("signal");
       std::thread t([] { poke(); });
       gate.arrived();
       known(p);
       known(p);
       gate.open = true;
       t.join();
       quiet();
       known(p);
       leave(p);
     }},
    {"a closed connection is read while more comes",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       gate.set("served");
       std::thread t([&] { check(sock::close(p.near).ok(), "close"); });
       gate.arrived();
       say(p.far, 'x');
       std::this_thread::sleep_for(5ms);
       hang_up(p.far);
       std::this_thread::sleep_for(5ms);
       const auto from = Clock::now();
       gate.open = true;
       t.join();
       all_free_but(l);
       check(Clock::now() - from < 1500ms, "it was kept though the other side ended");
     },
     1},
    {"more comes to a closed connection than is read at once, and the end",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       const int room = 1 << 19;  // for all of it: what comes later has an event of its own
       option(slot(p.near).s, SOL_SOCKET, SO_RCVBUF, &room, sizeof room);
       gate.set("served");
       std::thread t([&] { check(sock::close(p.near).ok(), "close"); });
       say(p.far, 'x');
       gate.arrived();
       for (int i = 0; i < 40; ++i) say(p.far, 'x');
       std::vector<unsigned char> much(120000);
       sock::send_some(p.far, much.data(), much.size());
       hang_up(p.far);
       std::this_thread::sleep_for(5ms);
       const auto from = Clock::now();
       gate.open = true;
       t.join();
       all_free_but(l);
       check(Clock::now() - from < 1500ms, "it was kept though the other side ended");
     }},
    {"what was written last comes though more is being sent",
     [](Listener_ l) {
       const Pair p = join(l);
       known(p);
       Bytes b{};
       for (int i = 0; i < 4096; ++i) b.data[b.len++] = 'q';
       for (int i = 0; i < 50; ++i) say(p.far, 'x');
       check(sock::write<std::uint32_t>(p.near, b, {long_ms}).val() == 4096, "a write");
       check(sock::close(p.near).ok(), "close");
       say(p.far, 'x');
       std::this_thread::sleep_for(5ms);
       for (int i = 0; i < 50; ++i) say(p.far, 'x');
       std::size_t n = 0;
       char bin[512];
       for (ssize_t r = 1; r > 0;) {
         r = ::recv(p.far, bin, sizeof bin, 0);
         check(r >= 0, "the line was reset");
         n += static_cast<std::size_t>(r);
       }
       check(n == 4096, "the last bytes are lost");
       hang_up(p.far);
     }},
    {"a write waits for room, and a close ends it",
     [](Listener_ l) {
       const Pair p = join(l);
       Bytes b{};
       b.len = 4096;
       std::atomic<std::size_t> put = 0;
       for (;;) {
         const auto r = sock::write<std::uint32_t>(p.near, b);
         if (!r.ok()) break;
         put += r.v;
       }
       std::thread t([&] {
         const auto r = sock::write<std::uint32_t>(p.near, b, {long_ms});
         check(r.ok(), "a write is not woken");
         put += r.v;
       });
       std::vector<char> bin(1 << 16);
       std::size_t have = 0;
       std::this_thread::sleep_for(10ms);
       while (have < put || t.joinable()) {
         const bool some = sock::Peek{}(p.far).did == sock::Did::Some;
         const auto r = some ? ::recv(p.far, bin.data(), bin.size(), 0) : -1;
         if (r > 0) have += static_cast<std::size_t>(r);
         if (r <= 0) {
           if (t.joinable()) t.join();
           if (have >= put) break;
           std::this_thread::sleep_for(100us);
         }
       }
       check(have == put, "bytes are lost");
       while (sock::write<std::uint32_t>(p.near, b).ok()) {
       }
       std::thread u([&] {
         auto r = sock::write<std::uint32_t>(p.near, b, {long_ms});
         while (r.ok()) r = sock::write<std::uint32_t>(p.near, b, {long_ms});  // there was room
         check(r.e == NetError_::Stale_, "a write after a close");
       });
       std::this_thread::sleep_for(10ms);
       check(sock::close(p.near).ok(), "close");
       u.join();
       hang_up(p.far);
     }},
    {"a second reader, and ready",
     [](Listener_ l) {
       const Pair p = join(l);
       check(!ready(p.near, 10), "ready with nothing there");
       Reader r(p.near, long_ms);
       await([&] { return waits(p.near); }, "a read does not wait");
       fails(read(p.near, long_ms), NetError_::Invalid_, "a second reader");
       say(p.far, 'a');
       got(r.end(), 'a', "the first reader");
       std::thread t([&] { check(ready(p.near, long_ms), "ready"); });
       say(p.far, 'b');
       t.join();
       check(ready(p.near, long_ms), "ready, again");
       got(read(p.near, 0), 'b', "a read after ready");
       fails(read(p.near, 0), NetError_::Wait_, "nothing more");
       leave(p);
       fails(read(p.near, long_ms), NetError_::Stale_, "after a close");
     }},
    {"connect",
     [](Listener_ l) {
       const std::uint16_t port = sock::port(l).val();
       auto c = sock::connect("127.0.0.1", port, {long_ms});
       check(c.ok(), "connect");
       const Conn_ far = sock::accept(l, {long_ms}).val();
       Bytes b{};
       b.data[b.len++] = 'c';
       check(sock::write<std::uint32_t>(c.val(), b, {long_ms}).ok(), "a write");
       got(read(far, long_ms), 'c', "through connect");
       sock::drop(far);
       fails(read(c.val(), long_ms), NetError_::Closed_, "the end");
       sock::drop(c.val());
       const Listener_ gone = here();
       const std::uint16_t was = sock::port(gone).val();
       sock::drop(gone);
       c = sock::connect("127.0.0.1", was, {long_ms});
       check(!c.ok() && c.e == NetError_::Closed_, "a connect that is refused");
     }},
#ifndef _WIN32
    {"a signal while a connect is under way",
     [](Listener_ /*l*/) {
       // Nobody accepts, so that a connect stays under way once the queue is full.
       const Line full = ::socket(AF_INET, SOCK_STREAM, 0);
       sockaddr_in a{};
       a.sin_family = AF_INET;
       a.sin_addr.s_addr = htonl(INADDR_LOOPBACK);
       socklen_t len = sizeof a;
       check(::bind(full, reinterpret_cast<sockaddr*>(&a), sizeof a) == 0 &&
                 ::listen(full, 1) == 0 &&
                 ::getsockname(full, reinterpret_cast<sockaddr*>(&a), &len) == 0,
             "no listener");
       std::vector<Conn_> in;
       bz::Res<Conn_, NetError_> c = bz::Fail<NetError_>{NetError_::Failed_};
       while ((c = sock::connect("127.0.0.1", ntohs(a.sin_port), {100})).ok()) {
         in.push_back(c.val());
         check(in.size() < 16, "the queue is never full");
       }
       check(c.e == NetError_::Wait_, "the connect is not under way");
       cut = true;
       c = sock::connect("127.0.0.1", ntohs(a.sin_port), {100});
       check(!cut, "no signal came");
       check(!c.ok() && c.e == NetError_::Wait_, "a connect under way was taken for done");
       for (const Conn_ x : in) sock::drop(x);
       hang_up(full);
     }},
#endif
};
#endif

void all_free_but(Listener_ l) {
  await(
      [&] {
        for (std::uint32_t i = 0; i < sock::table().fresh.load(); ++i) {
          const std::scoped_lock g(sock::at(i).m);
          if (i != l.slot && sock::at(i).kind != sock::Kind::Free) return false;
        }
        return true;
      },
      "a slot is never free again");
}

int forced(const char* name) {
  for (const Order& o : orders) {
    as_light = o.light != 0 && name == std::string(o.name) + lightly;
    if (!as_light && std::strcmp(o.name, name) != 0) continue;
    // As many sources as workers, but where one is left without.
    const std::uint32_t n = std::max(workers(), as_light ? o.light : 1U);
    if (std::strncmp(name, "R11", 3) == 0)
      start(std::max(n, 2U), 1);
    else
      start(n, n);
    const Listener_ l = here();
    o.run(l);
    sock::drop(l);
    all_free();
    return 0;
  }
  std::fprintf(stderr, "no order %s\n", name);
  return 2;
}

// ---------------------------------------------------------------- stress

std::atomic<std::uint32_t> sessions = 0;

// echo gives back what comes, with deadlines so short that many pass.
void echo(Conn_ c, std::uint64_t x) {
  for (;;) {
    Bytes b{};
    const auto r = sock::read<std::uint32_t>(c, b, {static_cast<std::uint32_t>(next(x) % 4)});
    if (!r.ok() && r.e == NetError_::Wait_) continue;
    if (!r.ok()) break;
    for (std::size_t at = 0; at < b.len;) {
      const auto w =
          sock::write<std::uint32_t>(c, b, at, b.len, {static_cast<std::uint32_t>(next(x) % 4)});
      if (w.ok()) at += w.v;
      if (!w.ok() && w.e != NetError_::Wait_) {
        sock::drop(c);
        return;
      }
    }
  }
  sock::drop(c);
}

// Echoes is echo by a light task.
struct Echoes : light::Frame {
  Conn_ c;
  std::uint64_t x;
  std::atomic<std::uint32_t>* alive;
  Bytes b{};
  std::size_t at = 0;
  sock::Reading<std::uint32_t, 4096> in;
  sock::Writing<std::uint32_t> out;
  Echoes(Frame* up, Conn_ a, std::uint64_t y, std::atomic<std::uint32_t>* n)
      : Frame(up, &run_, nowhere), c(a), x(y), alive(n) {}
  static bool run_(Frame* f) { return static_cast<Echoes*>(f)->on(); }
  void most() { light::until(this, static_cast<std::uint32_t>(next(x) % 4)); }
  bool on() {
    for (;;) {
      if (s == 0) {
        b.len = 0;
        at = 0;
        most();
        in = sock::Reading<std::uint32_t, 4096>(c, b);
        s = 1;
      }
      if (s == 1) {
        if (!light::socket(this, in)) return false;
        const auto r = in.end();
        s = 0;
        if (!r.ok() && r.e == NetError_::Wait_) continue;
        if (!r.ok()) break;
      } else {
        if (!light::socket(this, out)) return false;
        const auto w = out.end();
        if (w.ok()) at += w.v;
        if (!w.ok() && w.e != NetError_::Wait_) break;
        s = 0;
      }
      if (at == b.len) continue;
      most();
      out = sock::Writing<std::uint32_t>(c, b, at, b.len);
      s = 2;
    }
    sock::drop(c);
    --*alive;
    return true;
  }
};

#ifndef BZ_TLS
// Plain is the other side of a connection.
struct Plain {
  Line s;
  int take(std::uint8_t* to, std::size_t n) const {
    return static_cast<int>(::recv(s, reinterpret_cast<char*>(to), n, 0));
  }
  int give(const std::uint8_t* from, std::size_t n) const {
    return static_cast<int>(sock::send_some(s, from, n));
  }
  void finish() const { ::shutdown(s, end_of_ours); }
};
#endif

// session sends numbered bytes and wants them back, all of them, though it may end
// its side together with the last.
void session(Listener_ l, std::uint64_t x) {
  const Line s = client(l);
#ifdef BZ_TLS
  Far far(s);
  far.greet();
#else
  Plain far{s};
#endif
  std::uint8_t out = 0;
  std::uint8_t in = 0;
  const auto take = [&](std::size_t n) {
    std::uint8_t buf[2048];
    while (n > 0) {
      const int r = far.take(buf, std::min(n, sizeof buf));
      check(r > 0, "an answer does not come");
      for (int i = 0; i < r; ++i) check(buf[i] == in++, "a wrong byte");
      n -= static_cast<std::size_t>(r);
    }
  };
  const std::uint64_t rounds = next(x) % 24;
  for (std::uint64_t k = 0; k < rounds; ++k) {
    std::uint8_t buf[2048];
    const std::size_t n = 1 + (next(x) % (next(x) % 8 == 0 ? 2048 : 32));
    for (std::size_t i = 0; i < n; ++i) buf[i] = out++;
    check(far.give(buf, n) == static_cast<int>(n), "a client cannot send");
    const bool last = k + 1 == rounds;
    if (last && next(x) % 2 == 0) far.finish();
    if (last && next(x) % 4 == 0) break;  // and does not wait for the answer
    take(n);
  }
  far.finish();
  std::uint8_t bin[4096];
  while (far.take(bin, sizeof bin) > 0) {
  }
  // Else the system keeps each port for half a minute, and has 16,000 of them for
  // all programs.
  const linger now{.l_onoff = 1, .l_linger = 0};
  option(s, SOL_SOCKET, SO_LINGER, &now, sizeof now);
  hang_up(s);
  ++sessions;
}

int stress(std::uint64_t from, int each) {
  seed = from;
  start(workers(), workers());
  const Listener_ l = here();
#ifdef BZ_TLS
  secure(l);
#endif
  std::atomic<bool> stop = false;
  std::atomic<std::uint32_t> alive = 0;
  std::thread accepting([&] {
    std::uint64_t x = from * 77 + 1;
    while (!stop) {
      const auto c = sock::accept(l, {static_cast<std::uint32_t>(next(x) % 20)});
      if (!c.ok()) {
        check(c.e == NetError_::Wait_ || c.e == NetError_::Full_, "an accept failed");
        continue;
      }
      ++alive;
      if (next(x) % 2 == 0) {
        go<Echoes>(c.v, next(x), &alive);
        continue;
      }
      std::thread([&alive, k = c.v, y = next(x)] {
        echo(k, y);
        --alive;
      }).detach();
    }
  });
  std::vector<std::thread> clients;
  for (std::uint64_t i = 0; i < 16; ++i)
    clients.emplace_back([&, i] {
      std::uint64_t x = (from + 1) * (i + 1) * 0x9E3779B97F4A7C15U | 1U;
      for (int k = 0; k < each; ++k) session(l, next(x));
    });
  for (std::thread& t : clients) t.join();
  stop = true;
  accepting.join();
  await([&] { return alive.load() == 0; }, "an echo never ends");
  sock::drop(l);
  all_free();
  std::printf("%u sessions\n", sessions.load());
  return 0;
}

}  // namespace

int main(int argc, char** argv) {
  int r = 2;
  if (argc == 2 && std::strcmp(argv[1], "list") == 0) {
    for (const Order& o : orders) {
      std::puts(o.name);
      if (o.light != 0) std::printf("%s%s\n", o.name, lightly);
    }
    r = 0;
  } else if (argc == 3 && std::strcmp(argv[1], "forced") == 0) {
#ifdef BZ_TLS
    // Nothing is open yet, and the second is past the end of the table.
    for (const Conn_ none : {Conn_{}, Conn_{.slot = 1U << 30U, .gen = 1}})
      check(sock::tls::version(none) == bz::pki::stale, "the version of no connection");
#endif
    r = forced(argv[2]);
  } else if (argc == 4 && std::strcmp(argv[1], "stress") == 0) {
    r = stress(static_cast<std::uint64_t>(std::atoll(argv[2])), std::atoi(argv[3]));
  }
  std::fflush(stdout);
  std::_Exit(r);
}
