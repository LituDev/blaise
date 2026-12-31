// Light tasks (spec 13.2). A function that may wait is compiled a second time,
// as a function that goes on from a number (internal/emit/light.go). Its frame
// holds what must outlive a wait, and the frames of the functions it calls. To
// wait, it gives false, and so do those that called it, out to the worker,
// which runs another task. The worker goes on with a task at its innermost
// frame, however deep that is.
namespace light {

struct Head;

struct Frame {
  bool (*run)(Frame*);    // true: ended. false: the task waits
  Frame* up;              // who called it
  const char* const* at;  // what each state waits for, for a person
  Head* task = nullptr;
  std::uint32_t s = 0;
#ifdef BZ_LIGHT_CHECKS
  int held = 0;  // what this frame has made and not yet released
#endif
  Frame(Frame* u, bool (*r)(Frame*), const char* const* a) : run(r), up(u), at(a) {}
};

// wipe overwrites what no one may read any more, and fresh does the same in a
// frame, where the address sanitizer then also stops who reads it.
template <class T>
inline void wipe([[maybe_unused]] T& x) {
#ifdef BZ_LIGHT_CHECKS
  std::memset(static_cast<void*>(std::addressof(x)), 0xA5, sizeof x);
#endif
}
template <class T>
inline void allow([[maybe_unused]] T& x) {
#ifdef BZ_LIGHT_ASAN
  __asan_unpoison_memory_region(std::addressof(x), sizeof x);
#endif
}
template <class T>
inline void fresh([[maybe_unused]] T& x) {
  allow(x);
  wipe(x);
#ifdef BZ_LIGHT_ASAN
  __asan_poison_memory_region(std::addressof(x), sizeof x);
#endif
}

// give is x = v, for an x that may have been overwritten at a wait. v is found
// first: what it reads of x must have been kept.
template <class T>
inline void give(T& x, std::type_identity_t<T> v) {
  allow(x);
  x = v;
}

// releases says that the end of a T does something. A Res has a destructor with
// g++ (Returned), which does nothing itself: what counts is what it holds.
template <class T>
inline constexpr bool releases = !std::is_trivially_destructible_v<T>;
template <class T, class E>
inline constexpr bool releases<Res<T, E>> = releases<T> || releases<E>;

// room is where a T starts. Owns is what the compiler believes of T.
template <bool Owns, class T>
inline void* room([[maybe_unused]] Frame* f, T& x) {
  static_assert(Owns || !releases<std::remove_const_t<T>>, "a value would never be released");
  allow(x);
#ifdef BZ_LIGHT_CHECKS
  if constexpr (Owns) ++f->held;
#endif
  return const_cast<std::remove_const_t<T>*>(  // NOLINT(cppcoreguidelines-pro-type-const-cast)
      std::addressof(x));
}
template <class T>
inline void drop([[maybe_unused]] Frame* f, T& x) {
#ifdef BZ_LIGHT_CHECKS
  if (--f->held < 0) trap("a light task released a value twice");
#endif
  std::destroy_at(std::addressof(x));
  fresh(x);
}

inline void begin([[maybe_unused]] Frame* f, [[maybe_unused]] int owned) {
#ifdef BZ_LIGHT_CHECKS
  f->held = owned;
#endif
}
// done ends a frame, and leaves what the function gives in r.
inline bool done([[maybe_unused]] const Frame* f) {
#ifdef BZ_LIGHT_CHECKS
  if (f->held != 0) trap("a light task did not release a value");
#endif
  return true;
}
template <class T>
inline bool done(Frame* f, Slot<T>& r, T&& x) {
  allow(r);
  new (&r) T(std::forward<T>(x));
  return done(f);
}

// enter is where the frame of a function that is called starts, and over ends it.
template <class F>
inline void* enter(Slot<F>& c) {
  allow(c);
  return &c;
}
template <class F>
inline void over(Slot<F>& c) {
  if constexpr (requires { c.ref().r_; }) std::destroy_at(&c.ref().r_.ref());
  fresh(c);
}
inline bool call(const Frame* up, Frame& f) {
  f.task = up->task;
  return f.run(&f);
}

// ------------------------------------------------ the scheduler of light tasks

// Each worker is a thread with a queue of tasks that are ready, a place for the
// one it woke last, and a wheel of deadlines. What comes from other threads, and
// what a queue has no room for, goes to one shared queue. A worker with nothing
// to do takes half of another's queue, and sleeps when there is none.
//
// All that are ready have their turn before one has a second, however many they are
// (sched_test.go counts it with one worker). So a queue with no room for a task sends
// that one to the end of the shared queue, and none that waits already; and a worker
// takes its part of the shared queue in batches, also while its own is never empty.
//
// What each atomic operation relies on (the tests force both orders of each,
// sched_test.go):
//
//   - *A queue.* Only its owner moves tail, after it has written the slot. Who
//     takes tasks, the owner or a thief, reads the slots first and then moves
//     head by compare and swap; if that fails it has nothing. A slot is written
//     again only after head has passed it, so a thief that read it too late
//     fails.
//   - *The word of a wait* (task::Waiter). A task is in one queue at most, and only
//     while no one runs it. It begins a wait while it still runs. When it has come
//     out of its frames its worker turns On into Parked; who wakes it ends the
//     wait. Whoever finds what the other left queues it: the waker finds Parked, or
//     the worker finds that the wait is over.
//   - *Going to sleep.* A worker first counts itself as idle, then looks at
//     every queue again. Who queues a task does so first, and then looks for idle
//     workers. All of it is sequentially consistent, so one of them sees the
//     other. The same holds for a new deadline and `until`. It stops searching
//     before it says that it sleeps. Where it sleeps, or that it was woken, is one
//     field under a lock: who wakes it reads the place and writes that it is woken
//     in one step, and a worker that wakes by itself leaves that as it is.
//   - *Searching.* While a worker searches, who queues a task wakes none. So one
//     that stops searching looks at every queue again, and the last one that
//     stops because it found something wakes another.
//   - *The watcher* is a thread that looks at the workers every millisecond while one
//     is awake. A worker that was in the same step the last time is held: what is
//     in its queue goes to the shared one. The watcher also sees to deadlines
//     that no worker saw in time, and to the sources that no one asks. It says that
//     it rests and then looks for a worker that is awake; one that wakes says so
//     first, and then looks whether the watcher rests.

struct Head;
struct Wheel;

constexpr std::uint64_t never = ~std::uint64_t{0};

// Timer is the place of a task in a wheel, whose lock guards it. It stays there when
// the wait is over, since nearly no wait lasts until its deadline and most are followed
// by another: what comes out of the wheel goes back in for the deadline of the wait that
// is on by then. So it lies there for the last deadline, or for an earlier time.
struct Timer {
  Head* task = nullptr;
  Timer* next = nullptr;
  Timer* before = nullptr;
  std::atomic<std::uint64_t> due = 0;       // the last deadline, in ms of the clock,
  std::atomic<std::uint64_t> number = 0;    // and the wait it ends: its task writes both
  std::atomic<std::uint64_t> when = never;  // what it lies in the wheel for; never: in none
  Wheel* wheel = nullptr;                   // the last one it was in
  std::uint8_t level = 0;
};

// Head is what the scheduler knows of a task.
struct Head : task::Waiter {
  Head() { light = true; }
  Timer timer{.task = this};
  task::Node one;               // its place in line, when it is in one only
  task::Node* nodes = nullptr;  // its places
  std::size_t n = 0;            // how many
  bool parked = false;          // it waited, and has yet to leave its lines
  bool sockets = false;         // for sockets as well
  Frame* leaf = nullptr;
  Head* queued = nullptr;  // the next in the shared queue
  std::uint32_t ms = 0;    // how long the wait may take, and until when,
  bool timed = false;      // once that is known
  std::uint8_t turns = 0;  // waits since it was put aside that did not wait
  std::uint32_t slot = 0;  // the task's, and its own among those of its function
  std::uint32_t root = 0;
  task::clock::time_point dl;
  void (*end)(Head*) = nullptr;
};

inline std::uint64_t in_ms(task::clock::time_point t) {
  return static_cast<std::uint64_t>(
      std::chrono::duration_cast<std::chrono::milliseconds>(t.time_since_epoch()).count());
}

// Wheel keeps deadlines so that adding and removing one cost the same however
// many there are: four rings of 64 slots, of 1, 64, 4,096 and 262,144 ms each. A
// deadline lies in the ring of the highest digit, in base 64, in which it differs
// from `at`, the time up to which all is done, and moves to a finer ring when its
// slot's turn comes.
struct Wheel {
  Mutex m;
  std::uint64_t at = 0;
  std::array<std::uint64_t, 4> full{};  // the slots with something in them
  std::array<std::array<Timer*, 64>, 4> slots{};
  std::atomic<std::uint64_t> soonest = never;  // no deadline is before it

  static unsigned slot(std::uint64_t when, unsigned level) {
    return static_cast<unsigned>(when >> (6 * level)) & 63U;
  }
  void put_l(Timer& t, std::uint64_t when) {
    const std::uint64_t differ = (at ^ when) | 1U;
    const unsigned level =
        std::min(3U, (63U - static_cast<unsigned>(std::countl_zero(differ))) / 6U);
    Timer*& first = slots[level][slot(when, level)];
    t.level = static_cast<std::uint8_t>(level);
    t.before = nullptr;
    t.next = first;
    if (first != nullptr) first->before = &t;
    first = &t;
    full[level] |= std::uint64_t{1} << slot(when, level);
    t.when.store(when);
  }
  void take_l(Timer& t) {
    const std::uint64_t when = t.when.load();
    if (when == never) return;
    Timer*& first = slots[t.level][slot(when, t.level)];
    (t.before != nullptr ? t.before->next : first) = t.next;
    if (t.next != nullptr) t.next->before = t.before;
    if (first == nullptr) full[t.level] &= ~(std::uint64_t{1} << slot(when, t.level));
    t.when.store(never);
  }
  // turn_l is when the next slot's turn comes, and its ring.
  std::uint64_t turn_l(unsigned& level) const {
    for (level = 0; level < 4; ++level) {
      if (full[level] == 0) continue;
      const unsigned now = slot(at, level);
      const auto ahead =
          static_cast<unsigned>(std::countr_zero(std::rotr(full[level], static_cast<int>(now))));
      const std::uint64_t each = std::uint64_t{1} << (6 * level);
      // Only the last ring may have gone round.
      const std::uint64_t turn = ((at / each) + ahead) * each;
      return turn > at || level == 0 ? turn : turn + (64 * each);
    }
    return never;
  }
  void note_l() {
    unsigned level = 0;
    soonest.store(turn_l(level));
  }
  // add puts t in, which may be in another wheel.
  void add(Timer& t, std::uint64_t when) {
    if (t.wheel != nullptr && t.wheel != this) t.wheel->remove(t);
    const std::scoped_lock g(m);
    take_l(t);
    if (soonest.load(std::memory_order_relaxed) == never)
      at = std::max(at, in_ms(task::clock::now()));
    when = std::max(when, at + 1);
    t.wheel = this;
    put_l(t, when);
    if (when < soonest.load(std::memory_order_relaxed)) note_l();
  }
  void remove(Timer& t) {
    const std::scoped_lock g(m);
    take_l(t);
    if (full[0] == 0 && full[1] == 0 && full[2] == 0 && full[3] == 0) soonest.store(never);
  }
  // pass wakes those whose time has come by now.
  void pass(std::uint64_t now, task::Wakes& wk);
};

struct alignas(128) Worker {
  std::atomic<std::uint32_t> head = 0;
  std::atomic<std::uint32_t> tail = 0;
  std::atomic<Head*> last = nullptr;  // the task it woke last, which it runs next
  std::array<std::atomic<Head*>, 256> queue{};
  Wheel wheel;
  Cond cv;                  // where it sleeps
  Worker* under = nullptr;  // the next of those who sleep
  std::uint32_t where = 0;  // in its bed, woken, or in a source (see below)
  bool look = false;        // it is to look at the deadlines again
  bool searching = false;
  std::uint8_t chain = 0;  // how often in a row it took `last`
  std::uint32_t ticks = 0;
  std::uint32_t batched = 0;  // the tail after its last batch of the shared queue
  std::uint32_t random = 1;
  std::atomic<std::uint32_t> turn = 0;  // odd while it runs a task, and another for each
  std::int64_t mean = 1000000;          // of the last tasks, in ns: long, until it is known
  std::uint32_t since = 0;              // the tick at which it was last taken, and when
  task::clock::time_point then;
  std::atomic<bool> relieved = false;  // another has its post: it leaves after its task

  bool empty() const { return head.load() == tail.load() && last.load() == nullptr; }
};

// Where a worker sleeps: on its condition variable, or in source k, which is
// `source` + k. The lock of the beds guards it.
constexpr std::uint32_t bed = 0;
constexpr std::uint32_t woken = 1;
constexpr std::uint32_t source = 2;

// Elsewhere is what gives the workers other places to sleep in: the event sources
// of the sockets, which are to come. Several workers may sleep at once, each in a
// source of its own.
struct Elsewhere {
  // take gives a source in which no one sleeps to the caller; false: there is none.
  bool (*take)(std::uint32_t& k);
  // sleep waits in k for an event, or until a time in ms; true when one came.
  bool (*sleep)(std::uint32_t k, std::uint64_t until);
  // leave gives k back, and wakes those whose event came.
  void (*leave)(std::uint32_t k);
  // rouse ends the sleep in k, or the next one when it has not begun.
  void (*rouse)(std::uint32_t k);
  // look wakes those whose event came and never waits: in the caller's source, or
  // in those of others too. True when it woke someone.
  bool (*look)(bool others);
  // left_alone does that in the sources no one asked for a while: for the watcher.
  void (*left_alone)();
};

// How much work, in ns, has to be in a worker's queue before it wakes another for
// it. To wake a thread takes longer on macOS than many a task runs, so there the
// tasks of less than a millisecond stay together. The watcher sees to it that they
// do not wait behind a long one.
#ifndef BZ_WAKE_AFTER
#ifdef __APPLE__
#define BZ_WAKE_AFTER 1000000
#else
#define BZ_WAKE_AFTER 0
#endif
#endif

#ifdef BZ_PARALLEL
// Parts is a parallel for as the workers see it (parts::Loop has the rest). A
// worker with no task to run joins a loop that wants help, and after each part
// looks for a task again. The thread of the loop could do all of it alone: that a
// worker comes late, or not at all, costs time and nothing else.
struct Parts {
  // What one() did: a part, or none, since none is left or since there is no room
  // for what a part gives.
  enum class Did : std::uint8_t { One, None, Full };

  Parts() = default;
  Parts(const Parts&) = delete;
  Parts& operator=(const Parts&) = delete;
  virtual ~Parts() = default;
  virtual Did one() = 0;

  // The lock of the loops guards these.
  Parts* next = nullptr;
  unsigned wanted = 0;  // how many more may join
  unsigned inside = 0;  // how many have
  bool over = false;    // none may any more
};

struct Loops {
  Mutex m;
  Cond left;  // the last worker left a loop
  Parts* first = nullptr;
  std::atomic<unsigned> wanted = 0;   // by all loops
  std::atomic<unsigned> helping = 0;  // how many workers help, or are about to
  std::atomic<bool> called = false;   // a task was queued, and no worker slept
};
inline Loops& loops() {
  static auto* all = new Loops;  // NOLINT(cppcoreguidelines-owning-memory): never freed
  return *all;
}
#endif

// For how many milliseconds every worker has to be in the same step before another
// thread is started.
#ifndef BZ_HELD
#define BZ_HELD 5
#endif

struct Sched {
  std::atomic<const Elsewhere*> elsewhere = nullptr;
  std::atomic<bool> started = false;
  Mutex starting;
  std::atomic<std::uint32_t> n = 0;   // it grows with the spare ones, up to most
  std::uint32_t posts = 0;            // how many are to work at once, at most
  std::atomic<std::uint32_t> up = 0;  // for how many of these a thread was started
  std::uint32_t most = 0;
  Worker* workers = nullptr;
  std::size_t stack = 0;  // of their threads

  Mutex m;  // the shared queue
  Head* first = nullptr;
  Head* end = nullptr;
  std::atomic<std::size_t> waiting = 0;  // how many are in it

  Mutex beds;  // who sleeps
  Worker* asleep = nullptr;
  Worker* spare = nullptr;                // those with no post, who are not idle:
  std::atomic<std::uint32_t> spares = 0;  // no task and no loop wakes them
  Worker* keeper = nullptr;               // the one that sleeps until a deadline
  std::atomic<std::uint64_t> until = 0;   // which one; 0 with no keeper
  std::atomic<std::uint32_t> idle = 0;    // how many sleep, or are about to
  std::atomic<std::uint32_t> search = 0;  // how many search

  std::int64_t wake_after = BZ_WAKE_AFTER;  // see there
  bool watched = true;                      // there is a watcher
  Mutex rest;                               // where the watcher rests while all sleep
  Cond rested;
  std::atomic<bool> resting = false;
};

inline Sched& sched() {
  static auto* s = new Sched;  // NOLINT(cppcoreguidelines-owning-memory): never freed
  return *s;
}

inline Worker*& self() {
  static thread_local Worker* w = nullptr;
  return w;
}

// share puts the tasks from first to end, linked by queued, in the shared queue.
inline void share(Head* first, Head* end, std::size_t n) {
  Sched& s = sched();
  end->queued = nullptr;
  const std::scoped_lock g(s.m);
  (s.end != nullptr ? s.end->queued : s.first) = first;
  s.end = end;
  s.waiting.fetch_add(n);
}

// signal ends the sleep of w, which is at where.
inline void signal(Worker& w, std::uint32_t where) {
  BZ_POINT("signal");
  if (where >= source)
    sched().elsewhere.load()->rouse(where - source);
  else
    w.cv.notify_one();
}

// awake tells the watcher that a worker does not sleep any more.
inline void awake() {
  Sched& s = sched();
  if (!s.resting.load()) return;
  {
    const std::scoped_lock g(s.rest);
  }  // it waits by now
  s.rested.notify_one();
}

// little reports whether by has so little work queued that it does it itself.
inline bool little(const Worker& by) {
  const Sched& s = sched();
  if (s.wake_after == 0 || !s.watched) return false;
  const std::size_t n =
      by.tail.load() - by.head.load() + (by.last.load() != nullptr ? 1U : 0U) + s.waiting.load();
  return static_cast<std::int64_t>(n) * by.mean < s.wake_after;
}

// get_up_l takes a worker that sleeps out of its bed, to be woken where it sleeps;
// nullptr: none does. The keeper is the last choice, since another would have to watch
// the deadlines for it.
inline Worker* get_up_l(std::uint32_t& where) {
  Sched& s = sched();
  Worker** at = &s.asleep;
  if (*at != nullptr && *at == s.keeper && (*at)->under != nullptr) at = &(*at)->under;
  Worker* w = *at;
  if (w == nullptr) return nullptr;
  *at = w->under;
  where = std::exchange(w->where, woken);
  s.idle.fetch_sub(1);
  if (w == s.keeper) {  // no other sleeps, or the next to search is to be it
    s.keeper = nullptr;
    s.until.store(0);
  }
  return w;
}

// stop_search says that w does not search any more; true when it was the last to.
inline bool stop_search(Worker& w) {
  return std::exchange(w.searching, false) && sched().search.fetch_sub(1) == 1;
}

// time_from has the mean time of the tasks of w taken from now on.
inline void time_from(Worker& w, task::clock::time_point now) {
  w.since = w.ticks;
  w.then = now;
}

// rouse is the one place that says when another worker wakes, after something was
// queued: at once, unless one searches already, or by, the worker that queued it,
// has little to do.
inline void rouse(const Worker* by) {
  Sched& s = sched();
  BZ_POINT("rouse");
  if (s.idle.load() == 0 || s.search.load() != 0) {
#ifdef BZ_PARALLEL
    // One that works on parts sees to it after its part. It counts itself first
    // and looks at the queues then, so one of the two sees the other.
    if (loops().helping.load() != 0) loops().called.store(true);
#endif
    return;
  }
  if (by != nullptr && little(*by)) return;
  std::uint32_t none = 0;
  if (!s.search.compare_exchange_strong(none, 1)) return;  // the woken one searches
  Worker* w = nullptr;
  std::uint32_t where = bed;
  {
    const std::scoped_lock g(s.beds);
    w = get_up_l(where);
  }
  if (w == nullptr) {
    s.search.fetch_sub(1);
    return;
  }
  signal(*w, where);
  awake();
}

#ifdef BZ_PARALLEL
// summon wakes up to n workers at once, for the parts of a loop. They search, as
// one that rouse wakes does.
inline void summon(unsigned n) {
  Sched& s = sched();
  while (n != 0 && s.idle.load() != 0) {
    std::array<Worker*, 16> up{};
    std::array<std::uint32_t, 16> where{};
    unsigned k = 0;
    {
      const std::scoped_lock g(s.beds);
      while (k < up.size() && k < n && (up[k] = get_up_l(where[k])) != nullptr) ++k;
      s.search.fetch_add(k);
    }
    if (k == 0) return;
    for (unsigned i = 0; i < k; ++i) signal(*up[i], where[i]);
    awake();
    n -= k;
  }
}
#endif

// newer is how many in the queue of w, whose thread this is, came after its last
// batch of the shared queue.
inline std::uint32_t newer(const Worker& w) {
  const std::uint32_t t = w.tail.load(std::memory_order_relaxed);
  return std::min(t - w.head.load(std::memory_order_acquire), t - w.batched);
}

// has_room reports whether what is ready goes to the queue of w. While others wait in
// the shared queue, half of it is kept free for the next batch of them. What came
// since the last one goes back in groups, for one lock each. A group is smaller than
// the turns between two batches (find), or it would never be full.
inline bool has_room(const Worker& w) {
  const std::uint32_t n =
      w.tail.load(std::memory_order_relaxed) - w.head.load(std::memory_order_acquire);
  if (n < w.queue.size() / 2) return true;
  return n < w.queue.size() && (sched().waiting.load() == 0 || newer(w) < 48);
}

// Emptied is what was in a queue, and has room for one more.
struct Emptied {
  std::array<Head*, 257> all;  // NOLINT(cppcoreguidelines-pro-type-member-init): n are filled
  std::uint32_t n;
};

// empty takes all that is in the queue of w, as a thief does. Any thread may call it.
inline void empty(Worker& w, Emptied& to) {
  for (;;) {
    std::uint32_t at = w.head.load(std::memory_order_acquire);
    const std::uint32_t n = w.tail.load(std::memory_order_acquire) - at;
    if (n > w.queue.size()) continue;  // head moved between the two
    for (std::uint32_t i = 0; i < n; ++i)
      to.all[i] = w.queue[(at + i) % w.queue.size()].load(std::memory_order_relaxed);
    to.n = n;
    BZ_POINT("empty");
    if (n == 0 || w.head.compare_exchange_strong(at, at + n)) return;
  }
}

// hand_on gives what w has queued to the others. Any thread may call it.
inline void hand_on(Worker& w) {
  Emptied out;
  empty(w, out);
  auto& [all, n] = out;
  if (Head* h = w.last.exchange(nullptr); h != nullptr) all[n++] = h;
  if (n == 0) return;
  for (std::uint32_t i = 0; i + 1 < n; ++i) all[i]->queued = all[i + 1];
  share(all[0], all[n - 1], n);
}

// put_back sends the newest of w, 128 at most, and h to the end of the shared queue,
// with one lock. None that came before them loses its place.
inline void put_back(Worker& w, Head* h) {
  Emptied out;
  empty(w, out);
  auto& [all, n] = out;
  const std::uint32_t t = w.tail.load(std::memory_order_relaxed);
  const std::uint32_t kept = n - std::min({n, t - w.batched, 128U});
  for (std::uint32_t i = 0; i < kept; ++i)
    w.queue[(t + i) % w.queue.size()].store(all[i], std::memory_order_relaxed);
  w.batched = t + kept;
  w.tail.store(t + kept);
  all[n] = h;
  for (std::uint32_t i = kept; i < n; ++i) all[i]->queued = all[i + 1];
  share(all[kept], h, n - kept + 1);
}

// put queues h behind the others of w, whose thread this is, or behind all that wait
// in the shared queue.
inline void put(Worker& w, Head* h) {
  if (!has_room(w)) {
    put_back(w, h);
    return;
  }
  const std::uint32_t t = w.tail.load(std::memory_order_relaxed);
  w.queue[t % w.queue.size()].store(h, std::memory_order_relaxed);
  BZ_POINT("put");
  w.tail.store(t + 1);
}

// batch takes what is w's part of the shared queue, with one lock: the first is
// given, the others go to the queue of w as far as it has room.
inline Head* batch(Worker& w) {
  Sched& s = sched();
  const std::size_t all = s.waiting.load();
  if (all == 0) return nullptr;
  std::uint32_t t = w.tail.load(std::memory_order_relaxed);
  const std::size_t room = w.queue.size() - (t - w.head.load(std::memory_order_acquire));
  const std::size_t most = std::min({all / s.posts, room, w.queue.size() / 2});
  Head* h = nullptr;
  {
    const std::scoped_lock g(s.m);
    h = s.first;
    if (h == nullptr) return nullptr;
    std::size_t n = 1;
    for (s.first = h->queued; n <= most && s.first != nullptr; ++n) {
      w.queue[t++ % w.queue.size()].store(s.first, std::memory_order_relaxed);
      s.first = s.first->queued;
    }
    if (s.first == nullptr) s.end = nullptr;
    // Before they leave the count they are in the queue: who looks at both sees them.
    w.tail.store(t);
    w.batched = t;
    s.waiting.fetch_sub(n);
  }
  return h;
}

inline Head* pop(Worker& w) {
  for (;;) {
    std::uint32_t at = w.head.load(std::memory_order_acquire);
    if (at == w.tail.load(std::memory_order_relaxed)) return nullptr;
    Head* h = w.queue[at % w.queue.size()].load(std::memory_order_relaxed);
    BZ_POINT("pop");
    if (w.head.compare_exchange_strong(at, at + 1)) return h;
  }
}

// ready queues n tasks that may go on, linked by queued, from any thread, and
// wakes at most one worker for them. What comes from no worker goes to the shared
// queue, never to a worker that may be held.
inline void ready(Head* first, Head* end, std::size_t n) {
  Worker* w = self();
  if (w == nullptr) {
    share(first, end, n);
  } else if (n == 1) {
    if (Head* old = w->last.exchange(first); old != nullptr) put(*w, old);
  } else {
    Head* h = first;
    for (; n != 0 && has_room(*w); --n) {
      Head* next = h->queued;  // it may run, and wait again, at once
      put(*w, h);
      h = next;
    }
    if (n != 0) share(h, end, n);
  }
  rouse(w);
}

// steal takes half of what is in the queue of from, whose first is given and the
// rest put in the empty queue of w. With last it takes what from is about to run
// too, if that has been so for a moment.
inline Head* steal(Worker& w, Worker& from, bool last) {
  for (;;) {
    std::uint32_t at = from.head.load(std::memory_order_acquire);
    const std::uint32_t n = from.tail.load(std::memory_order_acquire) - at;
    if (n > from.queue.size()) continue;  // head moved between the two
    if (n == 0) break;
    const std::uint32_t take = n - (n / 2);
    const std::uint32_t t = w.tail.load(std::memory_order_relaxed);
    Head* h = from.queue[at % from.queue.size()].load(std::memory_order_relaxed);
    for (std::uint32_t i = 1; i < take; ++i)
      w.queue[(t + i - 1) % w.queue.size()].store(
          from.queue[(at + i) % from.queue.size()].load(std::memory_order_relaxed),
          std::memory_order_relaxed);
    BZ_POINT("steal");
    if (!from.head.compare_exchange_strong(at, at + take)) continue;
    w.tail.store(t + take - 1);
    return h;
  }
  if (!last) return nullptr;
  Head* h = from.last.load();
  if (h == nullptr) return nullptr;
  std::this_thread::sleep_for(std::chrono::microseconds(3));
  return from.last.compare_exchange_strong(h, nullptr) ? h : nullptr;
}

inline void Wheel::pass(std::uint64_t now, task::Wakes& wk) {
  if (soonest.load() > now) return;
  const std::scoped_lock g(m);
  for (;;) {
    unsigned level = 0;
    const std::uint64_t turn = turn_l(level);
    if (turn > now) break;
    const unsigned i = slot(turn, level);
    Timer* t = slots[level][i];
    slots[level][i] = nullptr;
    full[level] &= ~(std::uint64_t{1} << i);
    at = turn;
    while (t != nullptr) {
      Timer& one = *t;
      t = t->next;
      one.when.store(never);
      BZ_POINT("out");
      const std::uint64_t number = one.number.load();
      if (const std::uint64_t due = one.due.load(); due > at) {
        put_l(one, due);
        continue;
      }
      BZ_POINT("late");
      task::claim({.w = one.task, .number = number}, task::How::Late, wk);
    }
  }
  at = std::max(at, now);
  note_l();
}

// deadlines wakes those whose time has come, of one worker or of all. Any thread
// may call it, for the worker that is held too.
inline void deadlines(Worker* only) {
  const Sched& s = sched();
  task::Wakes wk;
  const std::uint64_t now = in_ms(task::clock::now());
  if (only != nullptr) {
    only->wheel.pass(now, wk);
    return;
  }
  for (std::uint32_t i = 0; i < s.n; ++i) s.workers[i].wheel.pass(now, wk);
}

inline std::uint64_t soonest() {
  const Sched& s = sched();
  std::uint64_t t = never - 1;
  for (std::uint32_t i = 0; i < s.n; ++i) t = std::min(t, s.workers[i].wheel.soonest.load());
  return t;
}

inline bool queued() {
  const Sched& s = sched();
  if (s.waiting.load() != 0) return true;
  for (std::uint32_t i = 0; i < s.n; ++i)
    if (!s.workers[i].empty()) return true;
  return false;
}

// anything reports whether a worker has something to do.
inline bool anything() {
#ifdef BZ_PARALLEL
  if (loops().wanted.load() != 0) return true;
#endif
  return queued();
}

// nap sleeps until there may be something to do. After it w searches, if it was
// woken for that.
inline void nap(Worker& w) {
  Sched& s = sched();
  BZ_POINT("bored");
  stop_search(w);
  {
    const std::scoped_lock g(s.beds);
    w.where = bed;
    w.look = false;
    w.under = s.asleep;
    s.asleep = &w;
    s.idle.fetch_add(1);
  }
  BZ_POINT("nap");
  const bool more = anything();
  const Elsewhere* e = s.elsewhere.load();
  std::uint32_t k = 0;
  const bool out = !more && e != nullptr && e->take(k);
  std::unique_lock<Mutex> g(s.beds);
  for (bool up = more; !up && w.where != woken;) {
    const std::uint64_t t = soonest();
    if (s.keeper == nullptr || s.keeper == &w || t < s.until.load()) {
      BZ_POINT("keep");
      s.keeper = &w;
      s.until.store(t);
      if (soonest() < t) continue;  // one was added before it could be seen
    }
    w.look = false;
    const std::uint64_t until = s.keeper == &w && t < never - 1 ? t : never;
    if (out) {
      w.where = source + k;
      g.unlock();
      up = e->sleep(k, until);
      BZ_POINT("back");
      g.lock();
      if (w.where != woken) w.where = bed;
    } else {
      w.cv.wait_until(g,
                      until == never ? task::clock::now() + std::chrono::hours(1)
                                     : task::clock::time_point(std::chrono::milliseconds(until)),
                      [&w] { return w.where == woken || w.look; });
    }
    if (s.keeper == &w && in_ms(task::clock::now()) >= until) up = true;
  }
  w.searching = more || w.where == woken;
  if (w.where != woken) {
    Worker** at = &s.asleep;
    while (*at != &w) at = &(*at)->under;
    *at = w.under;
    s.idle.fetch_sub(1);
    if (more) s.search.fetch_add(1);
  }
  const bool kept = s.keeper == &w;
  if (kept) {
    s.keeper = nullptr;
    s.until.store(0);
  }
  const bool alone = s.asleep == nullptr;
  g.unlock();
  BZ_POINT("up");
  awake();
  time_from(w, task::clock::now());
  if (out) e->leave(k);
  if (w.searching) return;
  deadlines(nullptr);
  if (kept && !alone) rouse(nullptr);  // another is to keep the time
}

// elsewhere asks the event sources, if there are any.
inline bool elsewhere(bool others) {
  const Elsewhere* e = sched().elsewhere.load();
  return e != nullptr && e->look(others);
}

// time_tasks takes the mean time of the last tasks of w.
inline void time_tasks(Worker& w) {
  const auto now = task::clock::now();
  const std::int64_t each =
      std::chrono::duration_cast<std::chrono::nanoseconds>(now - w.then).count() /
      std::max(1U, w.ticks - w.since);
  w.mean = ((3 * w.mean) + each) / 4;
  time_from(w, now);
}

// find is the next task for w to run, or nullptr.
inline Head* find(Worker& w) {
  Sched& s = sched();
  // What comes from outside, and the deadlines of a worker that is busy with one
  // task for long, get their turn however much there is to do here.
  if (++w.ticks % 16 == 0 && s.wake_after != 0) time_tasks(w);
  if (w.ticks % 61 == 0) {
    Head* h = batch(w);  // before what comes now
    deadlines(nullptr);
    elsewhere(false);
    if (h != nullptr) return h;
  } else if (w.ticks % 16 == 0) {
    deadlines(&w);
  }
  if (w.chain < 3) {
    if (Head* h = w.last.load(); h != nullptr) {
      h = w.last.exchange(nullptr);
      if (h != nullptr) {
        ++w.chain;
        return h;
      }
    }
  } else if (Head* h = w.last.exchange(nullptr); h != nullptr) {
    put(w, h);
  }
  w.chain = 0;
  if (Head* h = pop(w); h != nullptr) return h;
  if (Head* h = batch(w); h != nullptr) return h;
  deadlines(nullptr);
  elsewhere(false);
  if (Head* h = w.last.exchange(nullptr); h != nullptr) return h;
  if (Head* h = pop(w); h != nullptr) return h;
  if (!w.searching) {
    if (2 * s.search.load() >= s.n - s.idle.load() - s.spares.load()) return nullptr;
    s.search.fetch_add(1);
    w.searching = true;
  }
  for (int round = 0; round < 4; ++round) {
    w.random = (w.random * 1664525U) + 1013904223U;
    for (std::uint32_t i = 0; i < s.n; ++i) {
      Worker& from = s.workers[((w.random >> 8U) + i) % s.n];
      if (&from == &w) continue;
      if (Head* h = steal(w, from, round == 3); h != nullptr) return h;
    }
    if (Head* h = batch(w); h != nullptr) return h;
  }
  if (!elsewhere(true)) return nullptr;
  if (Head* h = w.last.exchange(nullptr); h != nullptr) return h;
  return pop(w);
}

// step runs a task until it waits, gives way or ends.
inline void step(Worker& w, Head* h) {
  h->turns = 0;
  for (Frame* f = h->leaf; f->run(f);) {
    f = f->up;
    if (f != nullptr) continue;
    const std::uint32_t slot = h->slot;
    h->end(h);
    task::finish(slot);
    return;
  }
  BZ_POINT("park");
  std::uint64_t was = h->wait.load();
  if (task::how(was) == task::How::On &&
      h->wait.compare_exchange_strong(was, task::word(was >> 3U, task::How::Parked)))
    return;
  put(w, h);  // woken already, or it gives way
  rouse(&w);
}

// found is what w does when it searched and has something to do.
inline void found(Worker& w) {
  if (stop_search(w)) rouse(&w);
}

#ifdef BZ_PARALLEL
// join gives a loop that wants help, and leave ends the help.
inline Parts* join() {
  Loops& all = loops();
  const std::scoped_lock g(all.m);
  Parts* p = all.first;
  while (p != nullptr && p->wanted == 0) p = p->next;
  if (p == nullptr) return nullptr;
  --p->wanted;
  all.wanted.fetch_sub(1);
  ++p->inside;
  return p;
}
inline void leave(Parts& p, Parts::Did did) {
  Loops& all = loops();
  const std::scoped_lock g(all.m);
  if (did == Parts::Did::None) {
    all.wanted.fetch_sub(p.wanted);
    p.wanted = 0;
  } else if (did == Parts::Did::One && !p.over) {  // it left for a task
    ++p.wanted;
    all.wanted.fetch_add(1);
  }
  if (--p.inside == 0) all.left.notify_all();
}

// help works on the parts of a loop until a task is queued or no part is to be
// had. False when there was no loop, or first a task, which h is then. Each part is
// a turn, so to the watcher a long one looks like a long task.
inline bool help(Worker& w, Head*& h) {
  Loops& all = loops();
  all.helping.fetch_add(1);
  BZ_POINT("help");
  if (queued()) h = find(w);  // it was queued before this worker could be called
  Parts* p = h == nullptr ? join() : nullptr;
  if (p != nullptr) {
    found(w);
    for (Parts::Did did = Parts::Did::One;;) {
      const std::uint32_t turn = w.turn.load(std::memory_order_relaxed);
      w.turn.store(turn + 1, std::memory_order_relaxed);
      did = p->one();
      w.turn.store(turn + 2, std::memory_order_relaxed);
      if (++w.ticks % 61 == 0) {
        deadlines(nullptr);
        elsewhere(false);
      }
      const bool task = w.relieved.load() || !w.empty() || sched().waiting.load() != 0 ||
                        (all.called.load() && all.called.exchange(false));
      if (!task && did == Parts::Did::One) continue;
      leave(*p, did);
      break;
    }
    time_from(w, task::clock::now());  // parts say nothing of how long a task takes
  }
  all.helping.fetch_sub(1);
  return p != nullptr;
}

// ask wants n more workers for p.
inline void ask(Parts& p, unsigned n) {
  Loops& all = loops();
  {
    const std::scoped_lock g(all.m);
    p.wanted += n;
    all.wanted.fetch_add(n);
  }
  BZ_POINT("ask");
  summon(n);
}

inline void offer(Parts& p, unsigned n) {
  Loops& all = loops();
  {
    const std::scoped_lock g(all.m);
    Parts** at = &all.first;
    while (*at != nullptr) at = &(*at)->next;
    *at = &p;
  }
  ask(p, n);
}

// withdraw waits until no worker is in p, and none can come. All parts are taken by
// then, so it waits for one part of each worker at most.
inline void withdraw(Parts& p) {
  Loops& all = loops();
  std::unique_lock<Mutex> g(all.m);
  Parts** at = &all.first;
  while (*at != &p) at = &(*at)->next;
  *at = p.next;
  all.wanted.fetch_sub(p.wanted);
  p.wanted = 0;
  p.over = true;
  all.left.wait(g, [&p] { return p.inside == 0; });
}
#endif

// stand_down is what a worker does whose post another has: it waits until it is to
// take over from one that is held. Its wheel is looked at as before.
inline void stand_down(Worker& w) {
  Sched& s = sched();
  BZ_POINT("stand down");
  hand_on(w);
  stop_search(w);  // it was woken, and what for is another's now
  // Someone watches the deadlines, or will before all sleep.
  bool kept = false;
  {
    const std::scoped_lock g(s.beds);
    w.under = s.spare;
    s.spare = &w;
    s.spares.fetch_add(1);
    kept = s.keeper != nullptr || s.asleep == nullptr;
  }
  if (!kept || anything()) rouse(nullptr);
  {
    std::unique_lock<Mutex> g(s.beds);
    w.cv.wait(g, [&w] { return !w.relieved.load(); });
  }
  time_from(w, task::clock::now());
}

// relieve gives the post of w, which a task has held for long, to another thread,
// when no worker is free. The task of w goes on where it is. So as many workers as
// before have a post, and each post is one thread that is not known to be held.
// Only the watcher calls it.
inline void work(Worker& w);
inline bool relieve(Worker& w) {
  Sched& s = sched();
  Worker* to = nullptr;
  {
    const std::scoped_lock g(s.beds);
    if (s.asleep != nullptr) return false;
    to = s.spare;
    if (to != nullptr) {
      s.spare = to->under;
      s.spares.fetch_sub(1);
      w.relieved.store(true);
      to->relieved.store(false);
    }
  }
  if (to != nullptr) {
    to->cv.notify_one();
    return true;
  }
  const std::scoped_lock starting(s.starting);
  const std::uint32_t i = s.n.load();
  if (i >= std::min(s.most, s.up.load() + BZ_TASK_MAX)) {
    static bool said = false;
    if (!said)
      std::fprintf(stderr,
                   "blaise: long calculations hold all threads of the light tasks, and task_max "
                   "(%d) allows no more: the others wait for one to end\n",
                   BZ_TASK_MAX);
    said = true;
    return false;
  }
  to = new (&s.workers[i]) Worker;
  to->random = (i * 2654435769U) + 1;
  s.n.store(i + 1);
  if (task::spawn<work>(s.stack, *to)) {
    w.relieved.store(true);
    return true;
  }
  to->relieved.store(true);  // it never runs
  s.spares.fetch_add(1);
  s.most = i + 1;
  return false;
}

inline void work(Worker& w) {
  self() = &w;
  for (;;) {
    if (w.relieved.load(std::memory_order_relaxed)) {
      stand_down(w);
      continue;
    }
    Head* h = nullptr;
#ifdef BZ_PARALLEL
    if (loops().wanted.load() != 0 && help(w, h)) continue;
#endif
    if (h == nullptr) h = find(w);
    if (h == nullptr) {
      nap(w);
      continue;
    }
    found(w);
    const std::uint32_t turn = w.turn.load(std::memory_order_relaxed);
    w.turn.store(turn + 1, std::memory_order_relaxed);
    step(w, h);
    w.turn.store(turn + 2, std::memory_order_relaxed);
  }
}

inline bool all_rest() {
  const Sched& s = sched();
  return s.idle.load() + s.spares.load() == s.n;
}

// watch looks at the workers every millisecond while one of them is awake.
inline void watch(Sched& s) {
  struct Seen {
    std::uint32_t turn = 0;
    std::uint32_t held = 0;  // for so many milliseconds
  };
  std::vector<Seen> seen;
  for (std::uint32_t quiet = 0;;) {
    quiet = all_rest() ? quiet + 1 : 0;
    if (quiet > 10) {
      std::unique_lock<Mutex> g(s.rest);
      s.resting.store(true);
      BZ_POINT("rest");
      while (all_rest())
        s.rested.wait_until(g, task::clock::now() + std::chrono::hours(1),
                            [] { return !all_rest(); });
      s.resting.store(false);
      quiet = 0;
    }
    std::this_thread::sleep_for(std::chrono::milliseconds(1));
    seen.resize(s.n);
    Worker* longest = nullptr;
    std::uint32_t most = 0;
    bool all = true;
    for (std::uint32_t i = 0; i < seen.size(); ++i) {
      Worker& w = s.workers[i];
      Seen& was = seen[i];
      const std::uint32_t turn = w.turn.load(std::memory_order_relaxed);
      was.held = turn % 2 == 1 && turn == was.turn ? was.held + 1 : 0;
      was.turn = turn;
      if (was.held != 0) hand_on(w);
      if (w.relieved.load()) continue;
      all = all && was.held >= BZ_HELD;
      if (was.held > most) {
        most = was.held;
        longest = &w;
      }
    }
    // Only what no worker saw in time: the system may stop this thread at any point,
    // with the tasks it is about to queue.
    if (soonest() + 1 < in_ms(task::clock::now())) deadlines(nullptr);
    if (const Elsewhere* e = s.elsewhere.load(); e != nullptr) e->left_alone();
    if (!anything()) continue;
    rouse(nullptr);  // more than its worker does in a millisecond
    if (all && longest != nullptr && queued()) relieve(*longest);
  }
}

inline unsigned workers() {
  if (const char* e = std::getenv("BLAISE_WORKERS"); e != nullptr && *e != 0)
    return static_cast<unsigned>(std::clamp(std::strtol(e, nullptr, 10), 1L, 256L));
  return std::max(2U, std::thread::hardware_concurrency());
}

// start starts the workers, or only the first `want` of them; false when there can be
// none. A loop asks for as many as it has parts for: of more, those that wake first may
// be two on one core while another core rests.
inline bool start(std::size_t stack, unsigned want = UINT_MAX) {
  Sched& s = sched();
  static const unsigned all = workers();
  want = std::min(want, all);
  if (s.up.load(std::memory_order_acquire) >= want) return true;
  const std::scoped_lock g(s.starting);
  if (s.workers == nullptr) {
    s.most = all + BZ_TASK_MAX;
    // Never freed, and room only for the spare ones until they are needed.
    s.workers = static_cast<Worker*>(
        ::operator new(sizeof(Worker) * s.most, std::align_val_t{alignof(Worker)}));
    s.stack = stack;
    s.posts = all;
    s.watched = s.watched && task::spawn<watch>(stack, s);
  }
  std::uint32_t up = s.up.load();
  for (std::uint32_t i = s.n.load(); up < want && i < s.most; ++i, ++up) {
    Worker& w = *new (&s.workers[i]) Worker;
    w.random = (i * 2654435769U) + 1;
    s.n.store(i + 1);
    if (task::spawn<work>(stack, w)) {
      s.started.store(true);
      continue;
    }
    w.relieved.store(true);  // it never runs
    s.spares.fetch_add(1);
  }
  if (!s.started.load()) return false;
  s.up.store(up, std::memory_order_release);
  awake();
  return true;
}

// ------------------------------------------------ the waits of a light task

// settle takes the task out of the lines it waited in. It is the
// first thing after a wait, and before what might be another.
inline void settle(Head* h) {
  h->by = nullptr;
  if (!h->parked) return;
  h->parked = false;
  // A channel that woke a task which is in one line took it out of it.
  if (h->n == 1 && !h->sockets && task::how(*h) == task::How::Event)
    h->by = h->nodes[0].want.c;
  else
    h->by = task::unlist(h->nodes, h->n);
  h->sockets = false;
}

// late reports whether the deadline ended the last wait, and nothing else.
inline bool late(const Frame* f) { return task::how(*f->task) == task::How::Late; }

// give_way puts the task at the end of the queue once it has come out of its
// frames, which the caller sees to.
inline void give_way(Frame* f) {
  Head* h = f->task;
  h->leaf = f;
  h->wait.store(task::word(h->wait.load() >> 3U, task::How::Done));  // whoever wakes it now is late
}

inline void until(const Frame* f, std::uint32_t ms) {
  f->task->ms = ms;
  f->task->timed = false;
}

// tired reports whether the task has gone on for long at waits where it did not
// have to wait. It then gives way, so that others get their turn.
inline bool tired(Frame* f) {
  Head* h = f->task;
  if (++h->turns < 128) return false;
  task::took(*h);  // what it was woken for is for the next in line
  give_way(f);
  return true;
}

// sooner tells the keeper of a deadline that is before the one it sleeps for.
inline void sooner(std::uint64_t when) {
  Sched& s = sched();
  if (when >= s.until.load()) return;
  const std::scoped_lock g(s.beds);
  if (s.keeper == nullptr || when >= s.until.load()) return;
  s.keeper->look = true;
  signal(*s.keeper, s.keeper->where);
}

// time_up reports whether the time of the wait that h is at is up. It runs from the
// first look, and is asked before the task parks: once parked, its timer sees to it.
inline bool time_up(Head* h) {
  const auto now = task::clock::now();
  if (!std::exchange(h->timed, true)) h->dl = now + std::chrono::milliseconds(h->ms);
  return now >= h->dl;
}

// ticket begins a wait of this task, for anyone to wake (task::wake).
inline task::Ticket ticket(const Frame* f) { return task::open(*f->task); }

// aside puts the task aside until t is woken or the deadline passes, once it has
// come out of its frames. It is in n lines.
inline void aside(Frame* f, const task::Ticket& t, task::clock::time_point dl, std::size_t n = 0) {
  Head* h = f->task;
  h->leaf = f;
  h->n = n;
  h->parked = true;
  // The deadline is there before its number, and before the look at the wheel. Who takes
  // the timer out does the same from the other end, so one of the two sees the other.
  const std::uint64_t due = in_ms(dl) + 1;
  h->timer.due.store(due);
  h->timer.number.store(t.number);
  BZ_POINT("due");
  if (h->timer.when.load() <= due) return;
  BZ_POINT("add");
  self()->wheel.add(h->timer, due);
  BZ_POINT("timed");
  sooner(due);
}

// park puts the task aside until something of nodes may have come, or the deadline
// passes; false when its time is up. After it comes settle.
inline bool park(Frame* f, task::Node* nodes, std::size_t n) {
  Head* h = f->task;
  if (time_up(h)) return false;
  h->nodes = nodes;
  const task::Ticket t = ticket(f);
  aside(f, t, h->dl, n);
  task::list(t, nodes, n);
  return true;
}

// sleep waits for the deadline and nothing else.
inline bool sleep(Frame* f) {
  settle(f->task);
  return !tired(f) && !park(f, nullptr, 0);
}

// wait_for is task::wait_for for a light task, and is run again each time the task goes
// on. False: it waits. True: it is over.
template <class Op>
[[gnu::always_inline]] inline bool wait_for(Frame* f, Op op) {
  Head* h = f->task;
  settle(h);
  if (tired(f)) return false;
  while (!op.look(h->by)) {
    h->one = task::Node{.want = op.want()};
    if (park(f, &h->one, 1)) return false;
    if (op.late()) break;
  }
  return true;
}

template <class T, std::size_t N>
bool recv(Frame* f, Chan<T, N> c, Res<T, ChanError_>& to) {
  return wait_for(f, task::Receiving<T, N>{c, to});
}
template <class T, std::size_t N, class U>
bool send(Frame* f, Chan<T, N> c, U& x, Res<Unit, ChanError_>& to) {
  return wait_for(f, task::Sending<T, N, U>{c, x, to});
}
template <class J>
bool join(Frame* f, J t, Res<Unit, TaskError_>& to) {
  return wait_for(f, task::Joining<J>{t, to});
}
#ifdef BZ_HEAVY
template <class R>
bool heavy(Frame* f, task::Heavy<R>& h, Res<R, TaskError_>& to) {
  return wait_for(f, task::Calling<R>{h, to});
}
#endif

// ------------------------------------------------ the tasks

// Family is the memory of the tasks of one function, for dump.
struct Family {
  Family* next = nullptr;
  std::size_t (*n)() = nullptr;
  Head* (*at)(std::size_t) = nullptr;
};
inline std::atomic<Family*>& families() {
  static std::atomic<Family*> first = nullptr;
  return first;
}

// dump writes where each light task that waits stands, innermost first: for a
// debugger to call.
[[maybe_unused]] inline void dump() {
  int n = 0;
  for (const Family* one = families().load(); one != nullptr; one = one->next)
    for (std::size_t i = 0; i < one->n(); ++i) {
      const Head* h = one->at(i);
      if (task::how(*h) != task::How::Parked) continue;
      std::fprintf(stderr, "light task %d\n", ++n);
      for (const Frame* f = h->leaf; f != nullptr; f = f->up)
        std::fprintf(stderr, "    %s\n", f->at[f->s]);
    }
}

// Root is the memory of one task of the function whose frame is F: its
// arguments, which the frame may hold the addresses of, and the frame.
template <class F, class... A>
struct Root : Head {
  Slot<std::tuple<A...>> args;
  Slot<F> frame;
};

// roots is room for N tasks at once of the function R is of.
template <class R, std::size_t N>
task::Rows<R, N>& roots() {
  static auto* all = [] {
    static auto* t = new task::Rows<R, N>;  // NOLINT(cppcoreguidelines-owning-memory): never freed
    static Family f;
    f.n = []() -> std::size_t { return t->begun; };
    f.at = [](std::size_t i) -> Head* { return &(*t)[i]; };
    f.next = families().load();
    while (!families().compare_exchange_weak(f.next, &f)) {
    }
    return t;
  }();
  return *all;
}

// begun starts the function whose frame is F, of which N can run, as the task t.
template <class F, std::size_t N, class... A>
bool begun(std::size_t stack, Task& t, task::Group* group, A&... a) {
  using R = Root<F, A...>;
  if (!start(stack) || !task::begin(t, true, group)) return false;
  auto& all = roots<R, N>();
  std::uint32_t i = 0;
  if (!all.take(i)) {
    task::finish(t.slot);
    if (group == nullptr) task::ended(task::crew(t), t);
    return false;
  }
  R& r = all[i];
  r.slot = t.slot;
  r.root = i;
  new (&r.args) std::tuple<A...>(std::move(a)...);
  std::apply(
      [&r](A&... x) {
        auto give = []<class T>(T& y) -> decltype(auto) {
          if constexpr (std::is_copy_constructible_v<T>)
            return (y);  // NOLINT(readability-redundant-parentheses): a reference
          else
            return std::move(y);
        };
        new (enter(r.frame)) F(nullptr, give(x)...);
      },
      r.args.ref());
  r.leaf = &r.frame.ref();
  r.leaf->task = &r;
  r.end = [](Head* h) {
    R* q = static_cast<R*>(h);
    std::destroy_at(&q->args.ref());
    fresh(q->frame);
    roots<R, N>().give(q->root);  // before the task's slot and its group's room
  };
  ready(&r, &r, 1);
  return true;
}

template <class F, std::size_t N, class... A>
Res<Task, TaskError_> go(std::size_t stack, A... a) {
  Task t;
  if (!begun<F, N>(stack, t, nullptr, a...)) return Fail<TaskError_>{TaskError_::Full_};
  return Res<Task, TaskError_>::okv(t);
}

template <class F, std::size_t N, std::size_t Max, class... A>
Res<Unit, TaskError_> go_in(Tasks<Max>& in, std::size_t stack, A... a) {
  Task t;
  if (!begun<F, N>(stack, t, in.g, a...)) return Fail<TaskError_>{TaskError_::Full_};
  return Res<Unit, TaskError_>::okv(Unit{});
}

}  // namespace light

inline void task::add(Waiter& w, Wakes& wk) {
  auto& h = static_cast<light::Head&>(w);
  h.queued = nullptr;
  (wk.last != nullptr ? wk.last->queued : wk.first) = &h;
  wk.last = &h;
  ++wk.n;
}
inline void task::Wakes::flush() const { light::ready(first, last, n); }
#endif
