// ------------------------------------------------------------------ locks

// Mutex and Cond are what tasks and connections wait by. MinGW makes the
// library's of its POSIX threads, which take some 50 microseconds to wake another;
// those of Windows itself take a few.
#if defined(_WIN32) && (defined(BZ_TASKS) || defined(BZ_NET))
class Mutex {
  SRWLOCK l_ = SRWLOCK_INIT;
  friend class Cond;

 public:
  Mutex() = default;
  Mutex(const Mutex&) = delete;
  Mutex& operator=(const Mutex&) = delete;
  // Whoever has it is done in a fraction of a microsecond, and to sleep until
  // then takes 25 or more, so it is tried a while first, ever more rarely.
  void lock() noexcept {
    for (int turn = 1; turn <= 64; turn *= 2) {
      for (int k = 0; k < 4; ++k) {
        if (try_lock()) return;
        for (int i = 0; i < turn; ++i) YieldProcessor();
      }
    }
    AcquireSRWLockExclusive(&l_);
  }
  bool try_lock() noexcept { return TryAcquireSRWLockExclusive(&l_) != 0; }
  void unlock() noexcept { ReleaseSRWLockExclusive(&l_); }
};
class Cond {
  CONDITION_VARIABLE c_ = CONDITION_VARIABLE_INIT;

 public:
  Cond() = default;
  Cond(const Cond&) = delete;
  Cond& operator=(const Cond&) = delete;
  void notify_one() noexcept { WakeConditionVariable(&c_); }
  void notify_all() noexcept { WakeAllConditionVariable(&c_); }
  template <class F>
  void wait(std::unique_lock<Mutex>& lk, F done) {
    while (!done()) SleepConditionVariableSRW(&c_, &lk.mutex()->l_, INFINITE, 0);
  }
  template <class F>
  void wait_until(std::unique_lock<Mutex>& lk, std::chrono::steady_clock::time_point until,
                  F done) {
    while (!done()) {
      const auto left = until - std::chrono::steady_clock::now();
      if (left <= left.zero()) return;
      const auto ms = std::chrono::ceil<std::chrono::milliseconds>(left).count();
      SleepConditionVariableSRW(&c_, &lk.mutex()->l_,
                                static_cast<DWORD>(std::min<long long>(ms, 3600000)), 0);
    }
  }
};
#else
using Mutex = std::mutex;
using Cond = std::condition_variable;
#endif

// ------------------------------------------------------------------ tasks

// Tasks and channels (spec 13.1 to 13.5). A heavy task is a thread running one
// function, a light one is run by the scheduler further down; what a task
// shares with other code passes through channels, and either kind may be at
// the other end.
//
// Each channel has a lock of its own and two lines: of those who wait for
// something to come out of it, and of those who wait for room in it. A value
// sent wakes the first in line who can use it, and closing wakes everyone. The
// woken one looks again, and may find that another was there first.
//
//   - Who waits lists itself with the lock held and looks once more before it
//     lets go: what happens later finds it in line. A select is in the lines of
//     all its channels, of which it holds one lock at a time.
//   - Several may want to wake the same waiter: a channel, another one, its
//     deadline. The first to change the word of its wait does; to a channel it is
//     then as if the waiter were not in line.
//   - Each wait has a number, which its waiter never uses again. Who wakes names
//     it, so that one who comes too late wakes no later wait, nor the next task
//     in the same memory.
//   - A select woken by one channel may take another's arm. It then sees to it
//     that what woke it wakes the next (took).
//   - Who wakes touches a place in line only before it changes the word, or
//     while it holds the lock of its channel.
//
// The tables are made with new and never freed: a task still running when
// main returns must not find them destroyed.

// BZ_POINT names a place where another thread could come between. The tests of
// the scheduler stop a thread there, or delay it at random (sched_test.go).
#ifdef BZ_POINTS
}  // namespace bz
extern void bz_point(const char* name);
namespace bz {
#define BZ_POINT(name) ::bz_point(name)
#else
#define BZ_POINT(name) static_cast<void>(0)
#endif

// Slot is room for a T whose life starts and ends by hand.
template <class T>
struct Slot {
  alignas(T) std::byte raw[sizeof(T)];  // NOLINT(modernize-avoid-c-arrays)
  T& ref() {
    return *std::launder(
        reinterpret_cast<T*>(raw));  // NOLINT(cppcoreguidelines-pro-type-reinterpret-cast)
  }
};

namespace light {
struct Head;
}

namespace task {

#ifndef BZ_TASK_MAX
#define BZ_TASK_MAX 16
#endif
#ifndef BZ_LIGHT_MAX
#define BZ_LIGHT_MAX 1024
#endif
#ifndef BZ_CHAN_MAX
#define BZ_CHAN_MAX 16
#endif

using clock = std::chrono::steady_clock;

// What someone may wait for at a channel. The end of a task is a channel with
// nothing in it that is closed.
using Look = std::uint32_t;
constexpr Look items = 1;
constexpr Look room = 2;
constexpr Look drained = 4;  // closed and empty
constexpr Look shut = 8;     // closed

struct Node;
struct Line {
  Node* first = nullptr;
  Node* last = nullptr;
};

// ChanState is what of a channel does not depend on its type.
struct ChanState {
  Mutex m;
  std::array<Line, 2> lines;  // for what comes out, and for room
  std::size_t len = 0;
  std::size_t cap = 0;
  std::uint32_t gen = 0;
  bool used = false;
  bool closed = false;
};

struct Want {
  ChanState* c = nullptr;
  std::uint32_t gen = 0;
  Look look = 0;
};

// How a wait stands. On: its waiter still runs. Parked: it sleeps, or was put
// aside. The others are over: woken, too late, or never begun or given up.
enum class How : std::uint8_t { Done, On, Parked, Event, Late };

// Waiter is a thread or a light task. Its memory is never freed, so that it can
// be woken by who does not know whether it still waits.
struct Waiter {
  std::atomic<std::uint64_t> wait = 0;  // the number of its last wait, and its How
  bool light = false;                   // a light task, which is queued and not signalled
  ChanState* by = nullptr;              // the channel that woke it, if one did
};

inline std::uint64_t word(std::uint64_t number, How h) {
  return (number << 3U) | static_cast<std::uint64_t>(h);
}
inline How how(std::uint64_t word) { return static_cast<How>(word & 7U); }
inline How how(const Waiter& w) { return how(w.wait.load()); }

// Ticket is one wait of one waiter.
struct Ticket {
  Waiter* w = nullptr;
  std::uint64_t number = 0;
};

// open begins a wait of w, which only w itself does. It can be woken from here
// on, before it sleeps too.
inline Ticket open(Waiter& w) {
  const std::uint64_t number = (w.wait.load(std::memory_order_relaxed) >> 3U) + 1;
  w.wait.store(word(number, How::On), std::memory_order_release);
  return {.w = &w, .number = number};
}

// close gives up a wait before its waiter sleeps; false when it was woken.
inline bool close(const Ticket& t) {
  std::uint64_t was = word(t.number, How::On);
  return t.w->wait.compare_exchange_strong(was, word(t.number, How::Done));
}

// Node is a waiter's place in one line. The lock of its channel guards it.
struct Node {
  Want want;
  Ticket t{};
  Node* next = nullptr;
  Node* before = nullptr;
  bool on = false;
  bool woke = false;  // it was woken from here
};

template <class... W>
inline std::array<Node, sizeof...(W)> nodes(W... w) {
  return {Node{.want = w}...};
}

// Wakes holds the light tasks that were woken with a lock held, and queues them
// once it is released: it is declared before the lock.
struct Wakes {
#ifdef BZ_LIGHT
  light::Head* first = nullptr;
  light::Head* last = nullptr;
  std::size_t n = 0;
  Wakes() = default;
  Wakes(const Wakes&) = delete;
  Wakes& operator=(const Wakes&) = delete;
  ~Wakes() {
    if (first != nullptr) flush();
  }
  void flush() const;
#endif
};

// Pool keeps the Ts that no one has, for who needs one next. None is ever freed: who
// comes too late to wake finds the memory still there.
template <class T>
struct Pool {
  Mutex m;
  T* free = nullptr;  // linked by next

  // take gives one, a new one when there is none.
  T& take() {
    {
      const std::scoped_lock g(m);
      if (free != nullptr) return *std::exchange(free, free->next);
    }
    return *new T;  // NOLINT(cppcoreguidelines-owning-memory): never freed
  }
  void give(T& x) {
    const std::scoped_lock g(m);
    x.next = std::exchange(free, &x);
  }
};
template <class T>
inline Pool<T>& pool() {
  static auto* p = new Pool<T>;  // NOLINT(cppcoreguidelines-owning-memory): never freed
  return *p;
}

// Sleeper is a thread that waits.
struct Sleeper : Waiter {
  Mutex m;
  Cond cv;
  Sleeper* next = nullptr;
};

// sleeper is the one of this thread, which another has after its end.
#ifdef _WIN32
// Windows says when a thread ends: a thread_local of GCC 13 is freed before its destructor
// runs.
inline Sleeper& sleeper() {
  static const DWORD mine =
      FlsAlloc([](void* s) { pool<Sleeper>().give(*static_cast<Sleeper*>(s)); });
  auto* s = static_cast<Sleeper*>(FlsGetValue(mine));
  if (s == nullptr) {
    s = &pool<Sleeper>().take();
    FlsSetValue(mine, s);
  }
  s->by = nullptr;
  return *s;
}
#else
struct Lease {
  Sleeper& s = pool<Sleeper>().take();
  Lease() = default;
  Lease(const Lease&) = delete;
  Lease& operator=(const Lease&) = delete;
  ~Lease() { pool<Sleeper>().give(s); }
};
inline Sleeper& sleeper() {
  static thread_local const Lease mine;
  mine.s.by = nullptr;
  return mine.s;
}
#endif

#ifdef BZ_LIGHT
inline void add(Waiter& w, Wakes& wk);
#endif

// claim ends the wait t as h says and wakes its waiter, unless it is over. One
// change of one word does both, so nothing of a wake is left for later.
// NOLINTNEXTLINE(misc-const-correctness): light tasks are added to wk
inline bool claim(const Ticket& t, How h, [[maybe_unused]] Wakes& wk) {
  BZ_POINT("claim");
  std::uint64_t was = t.w->wait.load();
  do {
    if (was >> 3U != t.number) return false;
    if (how(was) != How::On && how(was) != How::Parked) return false;
  } while (!t.w->wait.compare_exchange_weak(was, word(t.number, h)));
  BZ_POINT("claimed");
  if (how(was) == How::On) return true;  // it sees so before it sleeps
#ifdef BZ_LIGHT
  if (t.w->light) {
    add(*t.w, wk);
    return true;
  }
#endif
  auto& s = static_cast<Sleeper&>(*t.w);
  {
    const std::scoped_lock g(s.m);
  }  // it sleeps by now
  s.cv.notify_one();
  return true;
}

// wake wakes from any thread, whether the waiter is a task or a thread. Of many
// it wakes at most one worker for all.
inline bool wake(const Ticket& t) {
  Wakes wk;
  return claim(t, How::Event, wk);
}
inline void wake(const Ticket* t, std::size_t n) {
  Wakes wk;
  for (std::size_t i = 0; i < n; ++i)
    if (t[i].w != nullptr) claim(t[i], How::Event, wk);
}

inline clock::time_point deadline(std::uint32_t ms) {
  return clock::now() + std::chrono::milliseconds(ms);
}

inline Line& line_of(ChanState& c, Look look) {
  return c.lines[(look & (room | shut)) != 0 ? 1 : 0];
}

inline void append_l(Node& n) {
  Line& at = line_of(*n.want.c, n.want.look);
  n.next = nullptr;
  n.before = at.last;
  (at.last != nullptr ? at.last->next : at.first) = &n;
  at.last = &n;
  n.on = true;
}

inline void remove_l(Node& n) {
  if (!n.on) return;
  Line& at = line_of(*n.want.c, n.want.look);
  (n.before != nullptr ? n.before->next : at.first) = n.next;
  (n.next != nullptr ? n.next->before : at.last) = n.before;
  n.on = false;
}

// wake_l wakes who is at n, which it takes out of its line.
inline bool wake_l(Node& n, Wakes& wk) {
  remove_l(n);
  n.woke = true;  // before, since the waiter may go on at once
  if (claim(n.t, How::Event, wk)) return true;
  n.woke = false;
  return false;
}

// wake_one wakes the longest waiting of those who can use what there now is in
// c, items or room.
inline void wake_one_l(ChanState& c, Look what, Wakes& wk) {
  for (Node* n = line_of(c, what).first; n != nullptr;) {
    Node& at = *n;
    n = n->next;
    if ((at.want.look & what) == 0) continue;  // waits for its closing only
    if (wake_l(at, wk)) return;
  }
}

inline void wake_all_l(const ChanState& c, Wakes& wk) {
  for (const Line& line : c.lines)
    while (line.first != nullptr) wake_l(*line.first, wk);
}

// ready_l reports whether what w waits for is there.
inline bool ready_l(const Want& w) {
  const ChanState& c = *w.c;
  if (!c.used || c.gen != w.gen) return (w.look & (drained | shut)) != 0;
  return ((w.look & items) != 0 && c.len > 0) ||
         ((w.look & room) != 0 && !c.closed && c.len < c.cap) ||
         ((w.look & drained) != 0 && c.closed && c.len == 0) || ((w.look & shut) != 0 && c.closed);
}

// list puts the wait t in line everywhere, or gives it up when something is there
// already.
inline void list(const Ticket& t, Node* nodes, std::size_t n) {
  for (std::size_t i = 0; i < n; ++i) {
    Node& at = nodes[i];
    at.t = t;
    BZ_POINT("list");
    const std::scoped_lock g(at.want.c->m);
    if (ready_l(at.want)) {
      close(t);
      return;
    }
    append_l(at);
  }
}

// unlist takes a waiter out of all lines and gives the channel that woke it.
inline ChanState* unlist(Node* nodes, std::size_t n) {
  ChanState* by = nullptr;
  for (std::size_t i = 0; i < n; ++i) {
    Node& at = nodes[i];
    if (at.t.w == nullptr) continue;  // never listed
    BZ_POINT("unlist");
    const std::scoped_lock g(at.want.c->m);
    remove_l(at);
    if (at.woke) by = at.want.c;
    at.woke = false;
    at.t = {};
  }
  return by;
}

// took is called by a select that goes on with an arm: the channel that woke it
// may still have what it was woken for, which is then the next one's.
inline void took(Waiter& w) {
  ChanState* c = w.by;
  if (c == nullptr) return;
  w.by = nullptr;
  Wakes wk;
  const std::scoped_lock g(c->m);
  if (!c->used) return;
  if (c->len > 0) wake_one_l(*c, items, wk);
  if (!c->closed && c->len < c->cap) wake_one_l(*c, room, wk);
}

// look spins for a moment to see whether what s waits for is about to come, as it
// mostly is where tasks work on the same thing: to sleep and be woken takes
// longer than most messages do. No more than half of the processors look at a
// time, so that there is always one for the task that is waited for.
inline void look(const Sleeper& s) {
  static const unsigned most = std::thread::hardware_concurrency() / 2;
  static std::atomic<unsigned> looking = 0;
  if (looking.fetch_add(1, std::memory_order_relaxed) < most) {
    const clock::time_point end = clock::now() + std::chrono::microseconds(30);
    do {
      for (int i = 0; i < 32 && how(s) == How::On; ++i) {
#if defined(__x86_64__) || defined(__i386__)
        __builtin_ia32_pause();
#elif defined(__aarch64__)
        __asm__ volatile("isb");
#endif
      }
    } while (how(s) == How::On && clock::now() < end);
  }
  looking.fetch_sub(1, std::memory_order_relaxed);
}

// sleep waits until t is woken; false when the deadline came first.
inline bool sleep(Sleeper& s, const Ticket& t, clock::time_point dl) {
  look(s);
  if (how(s) != How::On) return true;
  BZ_POINT("dozing");
  std::unique_lock<Mutex> lk(s.m);
  std::uint64_t was = word(t.number, How::On);
  if (s.wait.compare_exchange_strong(was, word(t.number, How::Parked))) {
    BZ_POINT("asleep");
    s.cv.wait_until(lk, dl, [&s] { return how(s) != How::Parked; });
    BZ_POINT("overslept");
    was = word(t.number, How::Parked);
    s.wait.compare_exchange_strong(was, word(t.number, How::Late));
  }
  return how(s) != How::Late;
}

// wait waits until something wanted may have come or the deadline passes. It
// gives false once the deadline has passed.
inline bool wait(Sleeper& s, Node* nodes, std::size_t n, clock::time_point dl) {
  if (clock::now() >= dl) return false;
  const Ticket t = open(s);
  list(t, nodes, n);
  sleep(s, t, dl);
  s.by = unlist(nodes, n);
  return true;
}

// What can be waited for at one channel is written once, for threads and for light
// tasks (Receiving, Sending, Joining, Calling), as three questions:
//
//   look(by)  does it now if it can, or finds that it never will: true when it is
//             over. by is the channel that woke who waits, if one did.
//   want()    where to wait until it may.
//   late()    the deadline has passed: true when that ends it, false when it was
//             over just before, which look then sees.
//
// wait_for asks them on a thread, and light::wait_for in a light task.
//
// What is asked twice, each look and where to wait, finds its slot once. That and look
// being part of the loop that asks it, and the loop of a light task part of its call, are
// for speed: without either a light task spends 4% more instructions on each message.
template <class Op>
inline void wait_for(Op op, std::uint32_t ms) {
  const clock::time_point dl = deadline(ms);
  for (const ChanState* by = nullptr; !op.look(by);) {
    Sleeper& w = sleeper();
    auto at = nodes(op.want());
    if (!wait(w, at.data(), 1, dl) && op.late()) return;
    by = w.by;
  }
}

// Rows is a table of N slots. The T of a slot is made when the slot is first
// taken and then stays, so that a large table takes only the memory it needs. The
// first is there from the start: a handle that was never given one names it, as a
// state that is a channel does before it has its first.
template <class T, std::size_t N>
struct Rows {
  Mutex m;
  std::uint32_t first = N;               // of those given back; N: none was
  std::atomic<std::uint32_t> begun = 0;  // slots from here on were never used
  std::array<std::uint32_t, N> next;     // given back too, after each
  std::array<Slot<T>, N> slots;

  Rows() { new (&slots[0]) T; }  // NOLINT: the arrays stay untouched
  T& operator[](std::size_t i) { return slots[i].ref(); }

  bool take(std::uint32_t& i) {
    const std::scoped_lock g(m);
    if (first != N) {
      i = first;
      first = next[i];
      return true;
    }
    if (begun == N) return false;
    i = begun;
    if (i != 0) new (&slots[i]) T;
    begun = i + 1;
    return true;
  }
  void give(std::uint32_t i) {
    const std::scoped_lock g(m);
    next[i] = first;
    first = i;
  }
};

}  // namespace task

// Chan names a slot of the table of channels of its type. A channel closed
// and emptied frees its slot; gen tells a later channel in the slot from it,
// and to the old name the channel is closed.
template <class T, std::size_t N>
struct Chan {
  std::uint32_t slot = 0;
  std::uint32_t gen = 0;
  bool operator==(const Chan&) const = default;
};

namespace task {

template <class T, std::size_t N>
struct ChanSlot : ChanState {
  std::array<T, N> ring{};
  std::size_t head = 0;
};

template <class T, std::size_t N>
inline Rows<ChanSlot<T, N>, BZ_CHAN_MAX>& chans() {
  static auto* t = new Rows<ChanSlot<T, N>,
                            BZ_CHAN_MAX>;  // NOLINT(cppcoreguidelines-owning-memory): never freed
  return *t;
}

template <class T, std::size_t N>
inline ChanSlot<T, N>& slot_of(Chan<T, N> c) {
  return chans<T, N>()[c.slot];
}

template <class T, std::size_t N>
inline Want want(Chan<T, N> c, Look look) {
  return Want{.c = &slot_of(c), .gen = c.gen, .look = look};
}

// is_l reports whether s is still the channel c, and not closed and emptied.
template <class T, std::size_t N>
inline bool is_l(const ChanSlot<T, N>& s, Chan<T, N> c) {
  return s.used && s.gen == c.gen;
}

template <class T, std::size_t N>
inline void free_if_done_l(ChanSlot<T, N>& s, std::uint32_t slot, Wakes& wk) {
  if (!s.closed || s.len != 0) return;
  s.used = false;
  wake_all_l(s, wk);
  chans<T, N>().give(slot);
}

template <class T, std::size_t N>
inline Res<Chan<T, N>, TaskError_> make() {
  std::uint32_t i = 0;
  if (!chans<T, N>().take(i)) return Fail<TaskError_>{TaskError_::Full_};
  ChanSlot<T, N>& s = chans<T, N>()[i];
  const std::scoped_lock g(s.m);
  s.used = true;
  s.closed = false;
  s.head = 0;
  s.len = 0;
  s.cap = N;
  ++s.gen;
  return Res<Chan<T, N>, TaskError_>::okv(Chan<T, N>{i, s.gen});
}

// put_l puts x in c if there is room, moving it out of x only then.
template <class T, std::size_t N>
inline bool put_l(ChanSlot<T, N>& s, Chan<T, N> c, T& x, Wakes& wk) {
  if (!is_l(s, c) || s.closed || s.len == N) return false;
  s.ring[(s.head + s.len) % N] = std::move(x);
  ++s.len;
  wake_one_l(s, items, wk);
  return true;
}

// get_l gives what is first in c to to, which is a std::optional or a value.
template <class T, std::size_t N, class U>
inline bool get_l(ChanSlot<T, N>& s, Chan<T, N> c, U& to, Wakes& wk) {
  if (!is_l(s, c) || s.len == 0) return false;
  to = std::move(s.ring[s.head]);
  s.head = (s.head + 1) % N;
  --s.len;
  if (s.closed)
    free_if_done_l(s, c.slot, wk);
  else
    wake_one_l(s, room, wk);
  return true;
}

// shut_l: c is closed, so nothing more can be sent on it.
template <class T, std::size_t N>
inline bool shut_l(const ChanSlot<T, N>& s, Chan<T, N> c) {
  return !is_l(s, c) || s.closed;
}

// drained_l: c is closed and empty, so nothing more will come from it.
template <class T, std::size_t N>
inline bool drained_l(const ChanSlot<T, N>& s, Chan<T, N> c) {
  return !is_l(s, c) || (s.closed && s.len == 0);
}

template <class T, std::size_t N>
inline bool try_send(Chan<T, N> c, T& x) {
  Wakes wk;
  ChanSlot<T, N>& s = slot_of(c);
  const std::scoped_lock g(s.m);
  return put_l(s, c, x, wk);
}

template <class T, std::size_t N>
inline bool take(Chan<T, N> c, std::optional<T>& to) {
  Wakes wk;
  ChanSlot<T, N>& s = slot_of(c);
  const std::scoped_lock g(s.m);
  return get_l(s, c, to, wk);
}
template <class T, std::size_t N>
inline std::optional<T> take(Chan<T, N> c) {
  std::optional<T> v(nothing());
  take(c, v);
  return v;
}

template <class T, std::size_t N>
inline bool is_shut(Chan<T, N> c) {
  ChanSlot<T, N>& s = slot_of(c);
  const std::scoped_lock g(s.m);
  return shut_l(s, c);
}

template <class T, std::size_t N>
inline bool closed(Chan<T, N> c) {
  ChanSlot<T, N>& s = slot_of(c);
  const std::scoped_lock g(s.m);
  return drained_l(s, c);
}

// Receiving takes what is next in c.
template <class T, std::size_t N>
struct Receiving {
  Chan<T, N> c;
  Res<T, ChanError_>& to;
  ChanSlot<T, N>& s = slot_of(c);

  [[gnu::always_inline]] bool look(const ChanState* /*by*/) {
    Wakes wk;
    const std::scoped_lock g(s.m);
    if (get_l(s, c, to.v, wk)) return to.ok_ = true;
    if (!drained_l(s, c)) return false;
    to.e = ChanError_::Closed_;
    return true;
  }
  Want want() const { return {.c = &s, .gen = c.gen, .look = items | drained}; }
  bool late() {
    to.e = ChanError_::Timeout_;
    return true;
  }
};

// Sending puts x in c, and moves it there unless it is const.
template <class T, std::size_t N, class U>
struct Sending {
  Chan<T, N> c;
  U& x;
  Res<Unit, ChanError_>& to;
  ChanSlot<T, N>& s = slot_of(c);

  [[gnu::always_inline]] bool look(const ChanState* /*by*/) {
    Wakes wk;
    const std::scoped_lock g(s.m);
    if (shut_l(s, c)) {
      to.e = ChanError_::Closed_;
      return true;
    }
    if constexpr (std::is_const_v<U>) {
      T y = x;
      to.ok_ = put_l(s, c, y, wk);
    } else {
      to.ok_ = put_l(s, c, x, wk);
    }
    return to.ok_;
  }
  Want want() const { return {.c = &s, .gen = c.gen, .look = room | shut}; }
  bool late() {
    to.e = ChanError_::Timeout_;
    return true;
  }
};

template <class T, std::size_t N>
inline Res<Unit, ChanError_> send(Chan<T, N> c, T x, std::uint32_t ms) {
  Res<Unit, ChanError_> to;
  wait_for(Sending<T, N, T>{c, x, to}, ms);
  return to;
}

template <class T, std::size_t N>
inline Res<T, ChanError_> recv(Chan<T, N> c, std::uint32_t ms) {
  Res<T, ChanError_> to;
  wait_for(Receiving<T, N>{c, to}, ms);
  return to;
}

// renew gives a state that is a channel a new one, and frees the one it was.
template <class T, std::size_t N>
inline void renew(Chan<T, N>& c) {
  {
    Wakes wk;
    ChanSlot<T, N>& s = slot_of(c);
    const std::scoped_lock g(s.m);
    if (is_l(s, c)) {
      s.closed = true;
      s.len = 0;
      free_if_done_l(s, c.slot, wk);
    }
  }
  c = make<T, N>().val();
}

template <class T, std::size_t N>
inline Unit close(Chan<T, N> c) {
  Wakes wk;
  ChanSlot<T, N>& s = slot_of(c);
  const std::scoped_lock g(s.m);
  if (is_l(s, c) && !s.closed) {
    s.closed = true;
    free_if_done_l(s, c.slot, wk);
    wake_all_l(s, wk);
  }
  return Unit{};
}

}  // namespace task

// Task names a slot of the table of tasks. It is joined once, which frees
// the slot; a join that times out leaves the slot to the task, which
// frees it when its function ends.
struct Task {
  std::uint32_t slot = 0;
  std::uint32_t gen = 0;
};

namespace task {

// Crew is what tasks share with who waits for their end: len is how many of them have
// not ended, and it is closed once no more can come. A group is one, which its owner
// closes to join it. The slot of a task is one too, of that task alone.
struct Crew : ChanState {
  bool abandoned = false;  // no one waits for it: the last to end gives it back

  // left is called when one of its tasks has ended. True: it is to be given back.
  bool left() {
    Wakes wk;
    const std::scoped_lock g(m);
    --len;
    if (len != 0) return false;
    if (closed) wake_all_l(*this, wk);
    if (abandoned) used = false;
    return abandoned;
  }
  // mine_l is a check on the checker, which lets each be joined once (C022): a second
  // join would wait for whoever has the memory next, and take it from them. Left out where
  // proofs are trusted: it is 1% of the instructions of a go and its join.
  void mine_l(std::uint32_t number) const {
    if (!trust_proofs && (!used || gen != number || abandoned)) trap("a task is joined twice");
  }
  // ended reports whether all have ended. True: it is to be given back.
  bool ended(std::uint32_t number) {
    const std::scoped_lock g(m);
    mine_l(number);
    closed = true;
    if (len == 0) used = false;
    return len == 0;
  }
  // abandon leaves its tasks to themselves, unless they have all ended meanwhile.
  bool abandon(std::uint32_t number) {
    BZ_POINT("abandon");
    const std::scoped_lock g(m);
    mine_l(number);
    if (len != 0) abandoned = true;
    return len != 0;
  }
};

// Group is a group of tasks, whose memory a later one has after it (Pool).
struct Group : Crew {
  Group* next = nullptr;
};

}  // namespace task

// Tasks is a group of at most N tasks (spec 13.2). It is joined once.
template <std::size_t N>
struct Tasks {
  task::Group* g = nullptr;
  std::uint32_t gen = 0;
};

namespace task {

// TaskSlot is a task. One in a group is abandoned from the start: it frees its slot
// itself.
struct TaskSlot : Crew {
  Group* group = nullptr;
  const char* call = nullptr;  // the function, when it is a call on a thread
};

#ifdef BZ_HEAVY
// Free counts the slots of heavy tasks that no one has: its len. Who waits for one
// is given it when it comes free, before anyone who comes later. So no one is
// passed over for ever.
struct Free : ChanState {
  Free() {
    used = true;
    gen = 1;
    len = BZ_TASK_MAX;
    cap = BZ_TASK_MAX;
  }
  bool take() {
    const std::scoped_lock g(m);
    if (len == 0) return false;
    --len;
    return true;
  }
  void give() {
    Wakes wk;
    BZ_POINT("give");
    const std::scoped_lock g(m);
    while (lines[0].first != nullptr)
      if (wake_l(*lines[0].first, wk)) return;
    ++len;
  }
};
#endif

// The slots of the heavy tasks come first, then those of the light ones.
struct TaskSlots {
  Rows<TaskSlot, BZ_TASK_MAX> heavy;
#ifdef BZ_LIGHT
  Rows<TaskSlot, BZ_LIGHT_MAX> light;
#endif
  std::atomic<std::size_t> running = 0;
#ifdef BZ_HEAVY
  Free free;
#endif

  TaskSlot& operator[](std::uint32_t i) {
#ifdef BZ_LIGHT
    if (i >= BZ_TASK_MAX) return light[i - BZ_TASK_MAX];
#endif
    return heavy[i];
  }
  bool take(std::uint32_t& i, [[maybe_unused]] bool is_light) {
#ifdef BZ_LIGHT
    if (is_light) {
      if (!light.take(i)) return false;
      i += BZ_TASK_MAX;
      return true;
    }
#endif
#ifdef BZ_HEAVY
    if (!free.take()) return false;
#endif
    return heavy.take(i);
  }
  void give(std::uint32_t i) {
#ifdef BZ_LIGHT
    if (i >= BZ_TASK_MAX) {
      light.give(i - BZ_TASK_MAX);
      return;
    }
#endif
    heavy.give(i);
#ifdef BZ_HEAVY
    free.give();
#endif
  }
};

inline TaskSlots& tasks() {
  static auto* t = new TaskSlots;  // NOLINT(cppcoreguidelines-owning-memory): never freed
  return *t;
}

// running is the number of tasks started and not yet finished, an
// abandoned one included, once they have had up to ms milliseconds to
// finish: a test's last line may be what lets its task end.
inline std::size_t running(std::uint32_t ms) {
  const clock::time_point dl = deadline(ms);
  for (;;) {
    const std::size_t n = tasks().running.load();
    if (n == 0 || clock::now() >= dl) return n;
    std::this_thread::sleep_for(std::chrono::microseconds(200));
  }
}

#ifdef BZ_TASKS
// group makes a group with no task in it.
template <std::size_t N>
inline Tasks<N> group() {
  Group* g = &pool<Group>().take();
  const std::scoped_lock held(g->m);
  g->used = true;
  g->closed = false;
  g->abandoned = false;
  g->len = 0;
  g->cap = N;
  return {g, ++g->gen};
}

// enter counts a new task in g, if there is room for it.
inline bool enter(Group& g) {
  const std::scoped_lock held(g.m);
  if (g.len == g.cap) return false;
  ++g.len;
  return true;
}

// leave is called when a task of g has ended.
inline void leave(Group& g) {
  BZ_POINT("leave");
  if (g.left()) pool<Group>().give(g);
}

inline void open_slot(Task& t, Group* group, const char* call = nullptr) {
  TaskSlot& s = tasks()[t.slot];
  const std::scoped_lock g(s.m);
  s.used = true;
  s.closed = true;
  s.len = 1;
  s.abandoned = group != nullptr;
  s.group = group;
  s.call = call;
  t.gen = ++s.gen;
  ++tasks().running;
}

// begin takes a slot for a new task, and a place in group if it is to be in one.
inline bool begin(Task& t, bool is_light, Group* group = nullptr) {
  if (group != nullptr && !enter(*group)) return false;
  if (!tasks().take(t.slot, is_light)) {
    if (group != nullptr) leave(*group);
    return false;
  }
  open_slot(t, group);
  return true;
}

inline void finish(std::uint32_t slot) {
  TaskSlot& s = tasks()[slot];
  Group* group = s.group;  // before another has the slot
  BZ_POINT("finish");
  if (s.left()) tasks().give(slot);
  if (group != nullptr) leave(*group);  // last: its room is then a slot's too
  --tasks().running;
}

inline Crew& crew(Task t) { return tasks()[t.slot]; }
inline void give(Task t) { tasks().give(t.slot); }

template <std::size_t N>
inline Crew& crew(Tasks<N> t) {
  return *t.g;
}
template <std::size_t N>
inline void give(Tasks<N> t) {
  pool<Group>().give(*t.g);
}

// ended reports whether t, a task or a group whose crew is all, has ended, and then gives
// it back.
template <class T>
inline bool ended(Crew& all, T t) {
  if (!all.ended(t.gen)) return false;
  give(t);
  return true;
}

inline Want want_end(Crew& all, std::uint32_t gen) {
  return {.c = &all, .gen = gen, .look = drained};
}

// Start is what a new thread runs: the closure of a go, which owns the
// task's arguments, some of them moved only (std::function would copy).
struct Start {
  std::uint32_t slot = 0;
  Start() = default;
  Start(const Start&) = delete;
  Start& operator=(const Start&) = delete;
  Start(Start&&) = delete;
  Start& operator=(Start&&) = delete;
  virtual ~Start() = default;
  virtual void run() = 0;
#ifdef BZ_HEAVY
  bool called = false;  // it is a Call
#endif
};

template <class F>
struct StartOf final : Start {
  F fn;
  explicit StartOf(F f) : fn(std::move(f)) {}
  void run() override { fn(); }
};

// entry is where the system starts a thread that runs Body on a T.
template <auto Body, class T>
#ifdef _WIN32
unsigned long __stdcall entry(void* arg) {
#else
void* entry(void* arg) {
#endif
  Body(*static_cast<T*>(arg));
  return {};
}

// spawn starts a thread that runs Body(arg). `stack` is stack_max, and the
// build checks that the task's frames as compiled fit in it, or in eight times
// it under the address sanitizer, whose frames carry redzones and share no
// slots (emit.CheckStack). The thread is given twice that limit, and 1 MiB
// more for the frames no .su file shows: the runtime's, the C library's and
// foreign code's. A guard of the limit's size lies below the stack, so that
// no frame steps over it into another thread's memory, as a frame larger
// than the one page of the default guard can.
template <auto Body, class T>
bool spawn(std::size_t stack, T& arg) {
#ifdef _WIN32
  void* h = ::CreateThread(nullptr, thread_size(stack), entry<Body, T>, &arg,
                           STACK_SIZE_PARAM_IS_A_RESERVATION, nullptr);
  if (h == nullptr) return false;
  ::CloseHandle(h);
  return true;
#else
  pthread_attr_t attr;
  pthread_attr_init(&attr);
  pthread_attr_setstacksize(&attr, thread_size(stack));
  pthread_attr_setguardsize(&attr, thread_limit(stack));
  pthread_attr_setdetachstate(&attr, PTHREAD_CREATE_DETACHED);
  pthread_t th;
  const bool started = pthread_create(&th, &attr, entry<Body, T>, &arg) == 0;
  pthread_attr_destroy(&attr);
  return started;
#endif
}

#ifdef BZ_HEAVY
// Hand is a thread that is kept after its task, for the next. One counts as free
// before its slot does. So whoever has a slot finds a free one, or there are fewer
// than BZ_TASK_MAX and it makes one.
struct Hand {
  Mutex m;
  Cond cv;
  Start* job = nullptr;
  bool runs = false;  // its thread was started
  Hand* next = nullptr;
};

// overdue says so once when every thread is held by a call that no one waits for any
// more: until one of them ends, no heavy task starts.
inline void overdue() {
  static std::atomic<bool> said = false;
  std::string names;
  if (tasks().heavy.begun.load() < BZ_TASK_MAX) return;
  for (std::uint32_t i = 0; i < BZ_TASK_MAX; ++i) {
    TaskSlot& s = tasks().heavy[i];
    const std::scoped_lock g(s.m);
    if (!s.used || !s.abandoned || s.call == nullptr) return;
    if (names.find(s.call) == std::string::npos)
      names += (names.empty() ? "" : ", ") + std::string(s.call);
  }
  if (said.exchange(true)) return;
  std::fprintf(stderr,
               "blaise: all %d threads of heavy tasks (task_max) are held by calls whose deadline "
               "has passed: %s\n",
               BZ_TASK_MAX, names.c_str());
}

// answered ends the call in slot, whose result is there: its caller is woken, or it
// is false when that one has gone on.
inline bool answered(std::uint32_t slot, Hand& me) {
  TaskSlot& s = tasks()[slot];
  Wakes wk;
  BZ_POINT("answer");
  const std::scoped_lock g(s.m);
  if (s.abandoned) return false;
  pool<Hand>().give(me);
  s.len = 0;
  wake_all_l(s, wk);
  return true;
}

// work runs one task on the thread of me.
inline void work(Start* st, Hand& me) {
  const std::uint32_t slot = st->slot;
  const bool called = st->called;
  st->run();
  if (called && answered(slot, me)) {  // st is its caller's now
    --tasks().running;
    return;
  }
  delete st;  // NOLINT(cppcoreguidelines-owning-memory): with the result, if there is one
  pool<Hand>().give(me);
  finish(slot);
}

inline void hand(Hand& me) {
  for (;;) {
    std::unique_lock<Mutex> g(me.m);
    me.cv.wait(g, [&me] { return me.job != nullptr; });
    Start* st = std::exchange(me.job, nullptr);
    g.unlock();
    work(st, me);
  }
}

// put_on runs st on a thread that is free, or on a new one.
inline bool put_on(std::size_t stack, Start* st) {
  Hand& h = pool<Hand>().take();
  {
    const std::scoped_lock g(h.m);
    h.job = st;
  }
  if (h.runs) {
    h.cv.notify_one();
    return true;
  }
  h.runs = true;  // before, since another may have it at once
  if (spawn<hand>(stack, h)) return true;
  h.runs = false;
  h.job = nullptr;
  pool<Hand>().give(h);
  return false;
}
#else
inline void thunk(Start& start) {
  const std::uint32_t slot = start.slot;
  start.run();
  // The closure, and the arguments it holds, are gone before join can
  // return: a release they run never overlaps what the joiner does next.
  delete &start;  // NOLINT(cppcoreguidelines-owning-memory)
  finish(slot);
}
inline bool put_on(std::size_t stack, Start* st) { return spawn<thunk>(stack, *st); }
#endif

// begun runs fn as the task t, on a thread of its own.
template <class F>
inline bool begun(std::size_t stack, F fn, Task& t, Group* group) {
  if (!begin(t, false, group)) return false;
  Start* st =
      new StartOf<F>(std::move(fn));  // NOLINT(cppcoreguidelines-owning-memory): thunk owns it
  st->slot = t.slot;
  if (put_on(stack, st)) return true;
  delete st;  // NOLINT(cppcoreguidelines-owning-memory)
  finish(t.slot);
  if (group == nullptr) ended(crew(t), t);
  return false;
}

template <class F>
inline Res<Task, TaskError_> go(std::size_t stack, F fn) {
  Task t;
  if (!begun(stack, std::move(fn), t, nullptr)) return Fail<TaskError_>{TaskError_::Full_};
  return Res<Task, TaskError_>::okv(t);
}

template <std::size_t N, class F>
inline Res<Unit, TaskError_> go(Tasks<N>& in, std::size_t stack, F fn) {
  Task t;
  if (!begun(stack, std::move(fn), t, in.g)) return Fail<TaskError_>{TaskError_::Full_};
  return Res<Unit, TaskError_>::okv(Unit{});
}

// Joining waits for the end of a Task, or of a group.
template <class T>
struct Joining {
  T t;
  Res<Unit, TaskError_>& to;
  Crew& all = crew(t);

  bool look(const ChanState* /*by*/) { return to.ok_ = ended(all, t); }
  Want want() const { return want_end(all, t.gen); }
  bool late() {
    to.e = TaskError_::Timeout_;
    return all.abandon(t.gen);
  }
};

template <class T>
inline Res<Unit, TaskError_> join(T t, std::uint32_t ms) {
  Res<Unit, TaskError_> to;
  wait_for(Joining<T>{t, to}, ms);
  return to;
}

#ifdef BZ_HEAVY
// Call is what `heavy f(args) within: ms` runs (spec 13.2): f with its arguments, and
// then its result. It is in memory of its own, which is the thread's when the
// deadline passes and the caller's otherwise.
template <class R>
struct Call : Start {
  std::optional<R> to;
  const char* name = nullptr;
};

template <class R, class F>
struct CallOf final : Call<R> {
  std::optional<F> fn;
  explicit CallOf(F f) : fn(std::move(f)) {}
  void run() override {
    (*fn)(this->to);
    fn.reset();  // what is left of the arguments goes before the caller goes on
  }
};

// Heavy is a call as its caller has it, which is mostly a light task that waits.
template <class R>
struct Heavy {
  Call<R>* c = nullptr;
  Task t;
  std::size_t stack = 0;
  bool runs = false;
};

template <class R, class F>
inline Heavy<R> heavy(std::size_t stack, const char* name, F fn) {
  auto* c = new CallOf<R, F>(std::move(fn));  // NOLINT(cppcoreguidelines-owning-memory)
  c->name = name;
  c->called = true;
  return {.c = c, .t = {}, .stack = stack, .runs = false};
}

template <class R>
inline void drop(Heavy<R>& h) {
  delete std::exchange(h.c, nullptr);  // NOLINT(cppcoreguidelines-owning-memory)
}

// begin starts h when there is a slot for it: given is one that it waited for. When
// the system makes no thread, h is dropped.
template <class R>
inline bool begin(Heavy<R>& h, bool given) {
  if (given)
    tasks().heavy.take(h.t.slot);
  else if (!tasks().take(h.t.slot, false))
    return false;
  open_slot(h.t, nullptr, h.c->name);
  h.c->slot = h.t.slot;
  h.runs = true;
  if (put_on(h.stack, h.c)) return true;
  finish(h.t.slot);
  ended(crew(h.t), h.t);
  drop(h);
  return true;
}

// Calling waits for a slot, starts h, and waits for its end.
template <class R>
struct Calling {
  Heavy<R>& h;
  Res<R, TaskError_>& to;

  bool look(const ChanState* by) {
    if (!h.runs && !begin(h, by == &tasks().free)) return false;
    to.e = TaskError_::Full_;
    if (h.c == nullptr) return true;
    if (!ended(crew(h.t), h.t)) return false;
    to = Res<R, TaskError_>::okv(std::move(*h.c->to));
    drop(h);
    return true;
  }
  Want want() const {
    if (h.runs) return want_end(crew(h.t), h.t.gen);
    Free& f = tasks().free;
    return {.c = &f, .gen = f.gen, .look = items};
  }
  bool late() {
    to.e = h.runs ? TaskError_::Timeout_ : TaskError_::Full_;
    if (!h.runs)
      drop(h);
    else if (!crew(h.t).abandon(h.t.gen))
      return false;
    else
      overdue();
    return true;
  }
};

template <class R>
inline Res<R, TaskError_> call(Heavy<R> h, std::uint32_t ms) {
  Res<R, TaskError_> to;
  wait_for(Calling<R>{h, to}, ms);
  return to;
}
#endif
#endif

}  // namespace task

#ifdef BZ_LIGHT
// A test build, and one with the address sanitizer, overwrites at each wait all
// that a light task does not keep, and counts what it must release.
#ifdef __SANITIZE_ADDRESS__
#define BZ_LIGHT_ASAN 1
#elif defined(__has_feature)
#if __has_feature(address_sanitizer)
#define BZ_LIGHT_ASAN 1
#endif
#endif
#if defined(BZ_TEST) || defined(BZ_LIGHT_ASAN)
#define BZ_LIGHT_CHECKS 1
#endif
#ifdef BZ_LIGHT_ASAN
}  // namespace bz
extern "C" void __asan_poison_memory_region(const volatile void* at, std::size_t n);
extern "C" void __asan_unpoison_memory_region(const volatile void* at, std::size_t n);
namespace bz {
#endif
