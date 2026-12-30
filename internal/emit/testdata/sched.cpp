// The orders that a race seldom shows, forced, and the scheduler under random
// delays: `sched forced NAME`, `sched list`, `sched stress SEED`. sched_test.go
// builds and runs it.
#define BZ_TASKS 1
#define BZ_LIGHT 1
#define BZ_HEAVY 1
#define BZ_POINTS 1
#ifndef BZ_TEST
#define BZ_TEST 1
#endif
#define BZ_TASK_MAX 64
#define BZ_LIGHT_MAX 20000
#define BZ_CHAN_MAX 6000
#include <sys/wait.h>
#include <unistd.h>

#include <csignal>
#include <cstring>
#include <string>

#include "blaise.hpp"

namespace {

using namespace std::chrono_literals;
using bz::Chan;
using bz::Task;
namespace light = bz::light;
namespace task = bz::task;

constexpr std::size_t stack = 262144;
constexpr std::size_t room = BZ_LIGHT_MAX;
constexpr std::uint32_t long_ms = 20000;  // no wait takes that long unless a wake is lost

void check(bool ok, const char* what) {
  if (ok) return;
  std::fprintf(stderr, "FAILED: %s\n", what);
  std::fflush(stderr);
  std::_Exit(1);
}

template <class F>
void await(F done, const char* what) {
  const auto end = std::chrono::steady_clock::now() + 5s;
  while (!done()) {
    check(std::chrono::steady_clock::now() < end, what);
    std::this_thread::sleep_for(20us);
  }
}

// ---------------------------------------------------------------- points

// Gate stops the first thread that comes to a point until it is opened, or the first
// that is no worker.
struct Gate {
  std::atomic<const char*> at = nullptr;
  std::atomic<bool> here = false;
  std::atomic<bool> open = false;
  std::atomic<bool> outside = false;

  void set(const char* name, bool no_worker = false) {
    here = false;
    open = false;
    outside = no_worker;
    at = name;
  }
  void arrived(const char* what) {
    await([this] { return here.load(); }, what);
  }
  void pass(const char* name) {
    const char* want = at.load();
    if (want == nullptr || std::strcmp(want, name) != 0) return;
    if (outside && light::self() != nullptr) return;
    if (!at.compare_exchange_strong(want, nullptr)) return;
    here = true;
    await([this] { return open.load(); }, "a gate was never opened");
  }
};
Gate gates[2];
std::atomic<std::uint64_t> seed = 0;
std::atomic<std::uint64_t> spins = 0;

}  // namespace

void bz_point(const char* name) {
  for (Gate& g : gates) g.pass(name);
  const std::uint64_t s = seed.load(std::memory_order_relaxed);
  if (s == 0) return;
  static std::atomic<std::uint64_t> threads = 0;
  thread_local std::uint64_t x = s * 0x9E3779B97F4A7C15U + ++threads * 0xD1B54A32D192ED03U;
  x ^= x << 13;
  x ^= x >> 7;
  x ^= x << 17;
  switch (x % 64) {
    case 0: std::this_thread::sleep_for(std::chrono::microseconds(x >> 58)); break;
    case 1:
    case 2:
    case 3: std::this_thread::yield(); break;
    case 4:
    case 5:
      for (std::uint64_t i = x >> 56; i != 0; --i) spins.fetch_add(1, std::memory_order_relaxed);
      break;
    default: break;
  }
}

namespace {

// ---------------------------------------------------------------- tasks

using Numbers = Chan<std::uint32_t, 1>;

Numbers chan() { return task::make<std::uint32_t, 1>().val(); }

const char* const nowhere[] = {"?", "?", "?", "?", "?", "?", "?", "?"};

// Take receives one number and adds it to a sum; a failed wait counts apart.
struct Take : light::Frame {
  Numbers c;
  std::uint32_t ms;
  std::atomic<std::uint32_t>* sum;
  std::atomic<std::uint32_t>* failed;
  bz::Res<std::uint32_t, bz::ChanError_> r;
  Take(Frame* up, Numbers n, std::uint32_t m, std::atomic<std::uint32_t>* a,
       std::atomic<std::uint32_t>* f)
      : Frame(up, &run_, nowhere), c(n), ms(m), sum(a), failed(f) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Take*>(f);
    switch (h->s) {
      case 0:;
        light::until(h, h->ms);
        h->s = 1;
        [[fallthrough]];
      case 1:;
        if (!light::recv(h, h->c, h->r)) return false;
        if (h->r.ok())
          *h->sum += h->r.val();
        else
          ++*h->failed;
        return true;
      default: return true;
    }
  }
};

Task take(Numbers c, std::uint32_t ms, std::atomic<std::uint32_t>& sum,
          std::atomic<std::uint32_t>& failed) {
  auto t = light::go<Take, room, Numbers, std::uint32_t, std::atomic<std::uint32_t>*,
                     std::atomic<std::uint32_t>*>(stack, c, ms, &sum, &failed);
  check(t.ok(), "a task could not start");
  return t.val();
}

// Pick waits at two channels and takes from the first that has something, b
// before a.
struct Pick : light::Frame {
  Numbers a, b;
  std::atomic<std::uint32_t>* sum;
  std::array<task::Node, 2> ws;
  std::optional<std::uint32_t> v;
  Pick(Frame* up, Numbers x, Numbers y, std::atomic<std::uint32_t>* n)
      : Frame(up, &run_, nowhere), a(x), b(y), sum(n) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Pick*>(f);
    if (h->s == 0) {
      h->ws = task::nodes(task::want(h->a, task::items), task::want(h->b, task::items));
      light::until(h, long_ms);
      h->s = 1;
    }
    light::settle(h->task);
    h->v = task::take(h->b);
    if (!h->v) h->v = task::take(h->a);
    if (h->v) {
      *h->sum += *h->v;
      task::took(*h->task);
      return true;
    }
    check(light::park(h, h->ws.data(), 2), "a select timed out");
    return false;
  }
};

// Counts counts itself.
struct Counts : light::Frame {
  std::atomic<std::uint32_t>* n;
  Counts(Frame* up, std::atomic<std::uint32_t>* to) : Frame(up, &run_, nowhere), n(to) {}
  static bool run_(Frame* f) {
    ++*static_cast<Counts*>(f)->n;
    return true;
  }
};

// Later is kept busy by its worker until it is let go, and then waits.
struct Later : light::Frame {
  static inline std::atomic<int> begun = 0;
  std::atomic<bool>* go;
  Numbers c;
  std::uint32_t ms;
  bz::Res<std::uint32_t, bz::ChanError_> r;
  Later(Frame* up, std::atomic<bool>* g, Numbers n, std::uint32_t m)
      : Frame(up, &run_, nowhere), go(g), c(n), ms(m) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Later*>(f);
    if (h->s == 0) {
      ++begun;
      while (!h->go->load()) std::this_thread::sleep_for(50us);
      if (h->ms == 0) return true;
      light::until(h, h->ms);
      h->s = 1;
    }
    return light::recv(h, h->c, h->r);
  }
};
using LaterRoot = light::Root<Later, std::atomic<bool>*, Numbers, std::uint32_t>;

Task later(std::atomic<bool>& go, Numbers c, std::uint32_t ms) {
  const int before = Later::begun;
  const Task t =
      light::go<Later, room, std::atomic<bool>*, Numbers, std::uint32_t>(stack, &go, c, ms).val();
  await([&] { return Later::begun != before; }, "a task does not run");
  return t;
}

void join(Task t) { check(task::join(t, long_ms).ok(), "a join timed out"); }
void send(Numbers c, std::uint32_t n) { check(task::send(c, n, long_ms).ok(), "a send failed"); }

// root is the memory of the task t, whose function is that of R.
template <class R>
R& root(Task t) {
  auto& all = light::roots<R, room>();
  std::size_t i = 0;
  while (all[i].slot != t.slot) check(++i < all.begun, "a task has no root");
  return all[i];
}

task::How state_of(Task t) {
  using R = light::Root<Take, Numbers, std::uint32_t, std::atomic<std::uint32_t>*,
                        std::atomic<std::uint32_t>*>;
  return task::how(root<R>(t));
}

std::uint32_t idle() { return light::sched().idle.load() + light::sched().spares.load(); }
bool kept() {
  const std::scoped_lock g(light::sched().beds);
  return light::sched().keeper != nullptr;
}

// quiet waits until every worker sleeps, and none counts as one that searches.
void quiet() {
  check(light::start(stack), "no workers");
  await([] { return idle() == light::sched().n && kept() && light::sched().search == 0; },
        "the workers do not sleep");
}

// once checks that no task was run again after its end.
void once() {
  std::this_thread::sleep_for(20ms);
  check(task::running(0) == 0, "a task ended twice");
}

// ---------------------------------------------------------------- the orders

std::atomic<std::uint32_t> sum = 0;
std::atomic<std::uint32_t> failed = 0;
std::atomic<bool> now = true;

// A message comes after the task listed itself and before it is put aside.
void woken_before_parked() {
  const Numbers c = chan();
  gates[0].set("park");
  const Task t = take(c, long_ms, sum, failed);
  gates[0].arrived("the task does not wait");
  send(c, 7);
  gates[0].open = true;
  join(t);
  check(sum == 7, "the message is lost");
  once();
}

void woken_after_parked() {
  const Numbers c = chan();
  const Task t = take(c, long_ms, sum, failed);
  await([&] { return state_of(t) == task::How::Parked; }, "the task is not put aside");
  send(c, 7);
  join(t);
  check(sum == 7, "the message is lost");
  once();
}

// The waker is about to wake the task, which still runs, and it is put aside.
void parked_while_woken() {
  const Numbers c = chan();
  gates[0].set("park");
  const Task t = take(c, long_ms, sum, failed);
  gates[0].arrived("the task does not wait");
  gates[1].set("claim");
  std::thread other([&] { send(c, 7); });
  gates[1].arrived("no one was woken");
  gates[0].open = true;
  await([&] { return state_of(t) == task::How::Parked; }, "the task is not put aside");
  gates[1].open = true;
  other.join();
  join(t);
  check(sum == 7, "the message is lost");
  once();
}

// A message comes between the look at a channel and the place in its line.
void sent_before_listed() {
  const Numbers c = chan();
  gates[0].set("list");
  const Task t = take(c, long_ms, sum, failed);
  gates[0].arrived("the task does not wait");
  send(c, 7);
  gates[0].open = true;
  join(t);
  check(sum == 7, "the message is lost");
}

// The same for a thread.
void thread_sent_before_listed() {
  const Numbers c = chan();
  gates[0].set("list");
  std::thread other([&] { sum += task::recv(c, long_ms).val(); });
  gates[0].arrived("the thread does not wait");
  send(c, 7);
  gates[0].open = true;
  other.join();
  check(sum == 7, "the message is lost");
}

// A thread is woken after it last looked, and before it says that it sleeps.
void thread_woken_while_dozing() {
  const Numbers c = chan();
  gates[0].set("dozing");
  std::thread other([&] { sum += task::recv(c, long_ms).val(); });
  gates[0].arrived("the thread does not sleep");
  send(c, 7);
  gates[0].open = true;
  other.join();
  check(sum == 7, "the message is lost");
}

// A thread is woken between saying that it sleeps and sleeping.
void thread_woken_before_asleep() {
  const Numbers c = chan();
  gates[0].set("asleep");
  std::thread other([&] { sum += task::recv(c, long_ms).val(); });
  gates[0].arrived("the thread does not sleep");
  std::thread sender([&] { send(c, 7); });
  std::this_thread::sleep_for(20ms);
  gates[0].open = true;
  sender.join();
  other.join();
  check(sum == 7, "the message is lost");
}

// The only worker is about to sleep, and has said so, when a task is queued.
void queued_before_the_last_look() {
  quiet();
  const Numbers c = chan();
  gates[0].set("nap");
  const Task first = later(now, c, 0);
  gates[0].arrived("the worker does not go to sleep");
  const Task t = take(c, long_ms, sum, failed);
  send(c, 7);
  gates[0].open = true;
  join(first);
  join(t);
  check(sum == 7, "a task was left in a queue");
}

// The task is queued, and the worker sleeps before the other looks for sleepers.
void asleep_before_the_look_for_sleepers() {
  quiet();
  const Numbers c = chan();
  gates[1].set("nap");
  join(later(now, c, 0));
  gates[1].arrived("the worker does not go to sleep");
  gates[0].set("rouse");
  std::atomic<bool> done = false;
  std::thread other([&] {
    const Task t = take(c, long_ms, sum, failed);
    join(t);
    done = true;
  });
  gates[0].arrived("nothing was queued");
  gates[1].open = true;  // it looks once more, and must find the task
  send(c, 7);
  await([&] { return sum == 7; }, "the worker slept past a queued task");
  gates[0].open = true;
  other.join();
}

// A thief has read the slots, and the owner runs what was in them and fills them
// again; and the owner has read a slot that a thief takes.
void thief_too_late() {
  auto owner = std::make_unique<light::Worker>();
  auto thief = std::make_unique<light::Worker>();
  std::vector<light::Head> heads(1000);
  std::vector<int> seen(heads.size());
  const auto ran = [&](light::Head* h) { ++seen[static_cast<std::size_t>(h - heads.data())]; };
  std::size_t next = 0;
  for (; next < 4; ++next) light::put(*owner, &heads[next]);
  gates[0].set("steal");
  std::thread other([&] {
    if (light::Head* h = light::steal(*thief, *owner, false); h != nullptr) ran(h);
  });
  gates[0].arrived("the thief finds nothing");
  for (int i = 0; i < 4; ++i) ran(light::pop(*owner));
  for (int i = 0; i < 256; ++i) light::put(*owner, &heads[next++]);
  gates[0].open = true;
  other.join();
  gates[0].set("pop");
  std::thread second([&] {
    if (light::Head* h = light::pop(*owner); h != nullptr) ran(h);
  });
  gates[0].arrived("the owner finds nothing");
  light::Worker more;
  if (light::Head* h = light::steal(more, *owner, false); h != nullptr) ran(h);
  gates[0].open = true;
  second.join();
  // Fuller than it can be: the last go to the shared queue.
  for (; next < heads.size(); ++next) light::put(*owner, &heads[next]);
  while (light::Head* h = light::pop(*owner)) ran(h);
  while (light::Head* h = light::pop(*thief)) ran(h);
  while (light::Head* h = light::pop(more)) ran(h);
  light::sched().posts = light::sched().n = 1;  // no worker was started
  while (light::Head* h = light::batch(*owner)) {
    ran(h);
    while ((h = light::pop(*owner)) != nullptr) ran(h);
  }
  for (const int n : seen) check(n == 1, "a task ran twice, or never");
}

// A deadline is about to wake a task when a message does.
void message_before_deadline() {
  const Numbers c = chan();
  gates[0].set("late");
  const Task t = take(c, 5, sum, failed);
  gates[0].arrived("the deadline does not pass");
  std::thread sender([&] { send(c, 7); });
  await([&] { return state_of(t) != task::How::Parked; }, "the message wakes no one");
  gates[0].open = true;
  sender.join();
  join(t);
  check(sum == 7 && failed == 0, "the message is lost");
}

// A message is about to wake a task whose deadline does; it is then for the
// next in line, or for the first if that is quicker.
void deadline_before_message() {
  const Numbers c = chan();
  gates[0].set("claim");
  const Task t = take(c, 300, sum, failed);
  await([&] { return state_of(t) == task::How::Parked; }, "the task is not put aside");
  const Task u = take(c, 600, sum, failed);
  await([&] { return state_of(u) == task::How::Parked; }, "the task is not put aside");
  std::thread sender([&] { send(c, 7); });
  gates[0].arrived("the message wakes no one");
  await([&] { return state_of(t) != task::How::Parked; }, "the deadline wakes no one");
  gates[0].open = true;
  sender.join();
  join(t);
  join(u);
  check(sum == 7 && failed == 1, "the message is lost");
}

// A select is woken by one channel and takes from another: the next in line at
// the first is woken.
void select_takes_another() {
  const Numbers a = chan();
  const Numbers b = chan();
  gates[0].set("park");
  auto p = light::go<Pick, room, Numbers, Numbers, std::atomic<std::uint32_t>*>(stack, a, b, &sum);
  gates[0].arrived("the select does not wait");
  std::thread behind([&] { sum += task::recv(a, 3000).val(); });
  await(
      [&] {
        const std::scoped_lock g(task::slot_of(a).m);
        return task::slot_of(a).lines[0].first != task::slot_of(a).lines[0].last;
      },
      "no one is behind the select");
  std::this_thread::sleep_for(5ms);
  send(a, 1);
  send(b, 10);
  gates[0].open = true;
  join(p.val());
  const auto from = std::chrono::steady_clock::now();
  behind.join();
  check(std::chrono::steady_clock::now() - from < 1s, "the next in line was not woken");
  check(sum == 11, "a message is lost");
}

// A task ends between the look at it and the place in its line, and between the
// end of the time and the leaving of it.
void ended_before_listed() {
  const Numbers c = chan();
  const Task t = take(c, long_ms, sum, failed);
  await([&] { return state_of(t) == task::How::Parked; }, "the task is not put aside");
  gates[0].set("list");
  std::thread other([&] { join(t); });
  gates[0].arrived("the join does not wait");
  send(c, 7);
  await([] { return task::running(0) == 0; }, "the task does not end");
  gates[0].open = true;
  other.join();
  check(sum == 7, "the message is lost");
}

void ended_before_abandoned() {
  const Numbers c = chan();
  const Task t = take(c, long_ms, sum, failed);
  gates[0].set("abandon");
  bool ok = false;
  std::thread other([&] { ok = task::join(t, 1).ok(); });
  gates[0].arrived("the join does not time out");
  send(c, 7);
  await([] { return task::running(0) == 0; }, "the task does not end");
  gates[0].open = true;
  other.join();
  check(ok, "a task that had ended was abandoned");
  // Its slot is free again, once.
  Task x;
  Task y;
  check(task::begin(x, true) && task::begin(y, true) && x.slot != y.slot, "a slot was freed twice");
}

void ended_after_abandoned() {
  const Numbers c = chan();
  const Task t = take(c, long_ms, sum, failed);
  check(!task::join(t, 1).ok(), "the join does not time out");
  send(c, 7);
  await([] { return task::running(0) == 0; }, "the task does not end");
  Task x;
  Task y;
  check(task::begin(x, true) && task::begin(y, true) && x.slot == t.slot && y.slot != x.slot,
        "the slot of an abandoned task was not freed once");
}

// The last task of a group leaves it between the look at it and the place in its
// line, and between the end of the time and the leaving of it.
template <std::size_t N>
void take_in(bz::Tasks<N>& g, Numbers c, bool heavy) {
  bool ok = false;
  if (heavy)
    ok = task::go(g, stack, [c] {
           auto r = task::recv(c, long_ms);
           if (r.ok()) sum += r.val();
         }).ok();
  else
    ok = light::go_in<Take, room, N, Numbers, std::uint32_t, std::atomic<std::uint32_t>*,
                      std::atomic<std::uint32_t>*>(g, stack, c, long_ms, &sum, &failed)
             .ok();
  check(ok, "a task could not start in a group with room");
}

// both_wait waits until two wait for something to come out of c.
void both_wait(Numbers c) {
  await(
      [&] {
        const std::scoped_lock l(task::slot_of(c).m);
        const task::Node* n = task::slot_of(c).lines[0].first;
        return n != nullptr && n->next != nullptr;
      },
      "the tasks do not wait");
}

// unused is how many Ts no one has.
template <class T>
std::size_t unused() {
  const std::scoped_lock l(task::pool<T>().m);
  std::size_t n = 0;
  for (const T* x = task::pool<T>().free; x != nullptr; x = x->next)
    check(++n < 100, "something was given back twice");
  return n;
}
std::size_t groups_free() { return unused<task::Group>(); }

void group_ends(const char* point, bool in_time) {
  const Numbers c = chan();
  auto g = task::group<2>();
  take_in(g, c, false);
  take_in(g, c, true);
  Task t;
  check(!task::begin(t, true, g.g), "a third task in a group of two");
  both_wait(c);
  gates[0].set(point);
  bool ok = false;
  std::thread other([&] { ok = task::join(g, in_time ? long_ms : 1).ok(); });
  gates[0].arrived("the join does not come so far");
  send(c, 3);
  send(c, 4);
  await([] { return task::running(0) == 0; }, "the tasks do not end");
  gates[0].open = true;
  other.join();
  check(ok, "a group that had ended was abandoned");
  check(sum == 7, "a message is lost");
  check(groups_free() == 1, "the group was not given back once");
}
void group_ended_before_listed() { group_ends("list", true); }
void group_ended_before_abandoned() { group_ends("abandon", false); }

// The joiner sleeps already when the last one leaves.
void group_left_while_joined() {
  const Numbers c = chan();
  auto g = task::group<2>();
  take_in(g, c, false);
  take_in(g, c, true);
  std::thread other([&] { check(task::join(g, long_ms).ok(), "a group was not joined"); });
  await(
      [&] {
        const std::scoped_lock l(g.g->m);
        return g.g->lines[0].first != nullptr;
      },
      "the join does not wait");
  std::this_thread::sleep_for(5ms);
  send(c, 3);
  std::this_thread::sleep_for(5ms);
  const auto from = std::chrono::steady_clock::now();
  send(c, 4);
  other.join();
  check(std::chrono::steady_clock::now() - from < 5s, "the last to leave woke no one");
  check(sum == 7 && groups_free() == 1, "the group was not given back once");
}

// The tasks of an abandoned group give it back, and their slots, once.
void group_ended_after_abandoned() {
  const Numbers c = chan();
  auto g = task::group<2>();
  take_in(g, c, false);
  take_in(g, c, false);
  check(!task::join(g, 1).ok(), "the join does not time out");
  check(groups_free() == 0, "a group with tasks in it was given back");
  send(c, 3);
  send(c, 4);
  await([] { return task::running(0) == 0; }, "the tasks do not end");
  check(groups_free() == 1, "an abandoned group was not given back once");
  Task x;
  Task y;
  Task z;
  check(task::begin(x, true) && task::begin(y, true) && task::begin(z, true) && x.slot != y.slot &&
            x.slot < BZ_TASK_MAX + 2 && y.slot < BZ_TASK_MAX + 2 && z.slot == BZ_TASK_MAX + 2,
        "the slots of a group's tasks were not freed once");
}

// A group with room has room for the task too: what ended before has given all
// of its memory back. As much of it as the group holds is enough.
void group_has_room() {
  auto g = task::group<1>();
  std::atomic<std::uint32_t> n = 0;
  gates[0].set("leave");
  using C = Counts;
  check((light::go_in<C, 1, 1, std::atomic<std::uint32_t>*>(g, stack, &n).ok()), "no room");
  if (light::workers() > 0) {
    gates[0].arrived("the task does not leave");
    check(!(light::go_in<C, 1, 1, std::atomic<std::uint32_t>*>(g, stack, &n).ok()),
          "a task that has not left has left");
    gates[0].open = true;
  }
  for (int i = 0; i < 2000; ++i) {
    await(
        [&] {
          const std::scoped_lock l(g.g->m);
          return g.g->len == 0;
        },
        "a task does not leave its group");
    check((light::go_in<C, 1, 1, std::atomic<std::uint32_t>*>(g, stack, &n).ok()),
          "a group had room and its task had none");
  }
  check(task::join(g, long_ms).ok() && n == 2001, "a task of the group did not run");
}

// A worker adds a deadline and then is busy, so that only the keeper, which sleeps
// for a later one or is about to, can see to it.
void deadline_added(bool about_to) {
  const std::uint32_t n = light::workers();
  if (n < 2 || (about_to && n > 2)) return;
  quiet();
  const Numbers c = chan();
  const Task slow = take(c, 3600000, sum, failed);
  quiet();
  // The keeper also wakes when the deadline moves to a finer ring of the wheel,
  // and would see the new one by luck: not in the next seconds.
  while (light::sched().until.load() < light::in_ms(task::clock::now()) + 7000) {
    std::this_thread::sleep_for(50ms);
    quiet();
  }
  std::atomic<bool> go = false;
  std::atomic<bool> leave = false;
  const Task t = later(go, c, 20);
  Task other;
  if (about_to) {
    other = later(leave, c, 0);
    gates[0].set("keep");
    leave = true;
    gates[0].arrived("no worker is to keep the time");
  } else {
    await([&] { return idle() == n - 1 && kept(); }, "the others do not sleep");
  }
  gates[1].set("park");
  go = true;
  gates[1].arrived("the task does not wait");
  gates[0].open = true;
  const auto from = std::chrono::steady_clock::now();
  await([&] { return task::how(root<LaterRoot>(t)) == task::How::Late; },
        "a deadline was not seen");
  check(std::chrono::steady_clock::now() - from < 1s, "a deadline was seen too late");
  gates[1].open = true;
  join(t);
  if (about_to) join(other);
  send(c, 7);
  join(slow);
}
void deadline_added_before_the_last_look() { deadline_added(true); }
void deadline_added_while_asleep() { deadline_added(false); }

// Twice receives from a channel and then, with its timer in a wheel still, waits for
// nothing but its deadline. The clock comes to neither: tick says that it does.
struct Twice : light::Frame {
  Numbers c;
  std::uint32_t first, second;
  bz::Res<std::uint32_t, bz::ChanError_> r;
  Twice(Frame* up, Numbers x, std::uint32_t m, std::uint32_t n)
      : Frame(up, &run_, nowhere), c(x), first(m), second(n) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Twice*>(f);
    switch (h->s) {
      case 0:;
        light::until(h, h->first);
        h->s = 1;
        [[fallthrough]];
      case 1:;
        if (!light::recv(h, h->c, h->r)) return false;
        h->s = 2;
        light::aside(h, light::ticket(h), task::deadline(h->second));
        return false;
      default: light::settle(h->task); return true;
    }
  }
};
using TwiceRoot = light::Root<Twice, Numbers, std::uint32_t, std::uint32_t>;

// tick has every wheel pass what is due until then, whatever the clock says.
void tick(std::uint64_t until) {
  light::Sched& s = light::sched();
  task::Wakes wk;
  for (std::uint32_t i = 0; i < s.n; ++i) s.workers[i].wheel.pass(until, wk);
}

// Waits is a Twice at its first wait, whose timer is in a wheel.
struct Waits {
  Numbers c = chan();
  Task t;
  const TwiceRoot* at = nullptr;
  Waits(std::uint32_t first, std::uint32_t second)
      : t(light::go<Twice, room, Numbers, std::uint32_t, std::uint32_t>(stack, c, first, second)
              .val()),
        at(&root<TwiceRoot>(t)) {
    await([this] { return parked(); }, "the task is not put aside");
  }
  bool parked() const { return task::how(*at) == task::How::Parked; }
  // last has the timer come out of the wheel only once more, at the time it gives.
  std::uint64_t last() const {
    const std::uint64_t due = at->timer.due;
    tick(due - 1);
    return due;
  }
  // in_time checks that the deadline of the second wait ends it, and no time before.
  void in_time() const {
    await([this] { return parked() || task::running(0) == 0; }, "the task runs on");
    const std::uint64_t due = at->timer.due;
    tick(due - 1);
    check(parked(), "a deadline passed early");
    tick(due);
    check(!parked(), "a deadline was lost");
    join(t);
  }
};

// The timer of a wait comes out of the wheel, and before it is known for which deadline
// its task is woken, begins another wait and has looked at the timer.
void waits_again_as_the_timer_comes_out() {
  const Waits w(60000, 120000);
  const std::uint64_t due = w.last();
  gates[0].set("out");
  std::thread clock([due] { tick(due); });
  gates[0].arrived("the timer does not come out");
  gates[1].set("add");
  gates[1].open = true;
  send(w.c, 7);
  await([&] { return gates[1].here || w.parked(); }, "the task does not wait again");
  gates[0].open = true;
  clock.join();
  w.in_time();
}

// The same, but the timer comes out while the task begins the other wait.
void the_timer_comes_out_as_it_waits_again() {
  const Waits w(60000, 120000);
  const std::uint64_t due = w.last();
  gates[0].set("due");
  send(w.c, 7);
  gates[0].arrived("the task does not wait again");
  tick(due);
  gates[0].open = true;
  w.in_time();
}

// The timer lies in the wheel for a later deadline than that of the next wait. The long
// one is more than a slot of the last ring, 262,144 ms, and 30,000: so its slot's turn, when
// the timer comes out in any case, is after the short one at whatever time this runs.
void a_shorter_wait_after_a_long_one() {
  const Waits w(400000, 30000);
  send(w.c, 7);
  w.in_time();
}

// ---------------------------------------------------------------- tickets

// Guest waits by a ticket, which it hands out.
struct Guest : light::Frame {
  static inline task::Ticket last;
  static inline std::atomic<int> begun = 0;
  std::uint32_t ms;
  std::atomic<bool>* go;               // it does not leave before this
  std::atomic<std::uint32_t>* events;  // + 1 for an event, + 100 for the deadline
  Guest(Frame* up, std::uint32_t m, std::atomic<bool>* g, std::atomic<std::uint32_t>* n)
      : Frame(up, &run_, nowhere), ms(m), go(g), events(n) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Guest*>(f);
    if (h->s == 0) {
      const task::Ticket t = light::ticket(h);
      last = t;
      ++begun;
      while (!h->go->load()) std::this_thread::sleep_for(50us);
      h->s = 1;
      light::aside(h, t, task::deadline(h->ms));
      return false;
    }
    light::settle(h->task);
    *h->events += light::late(h) ? 100 : 1;
    return true;
  }
};
struct Guested {
  Task task;
  task::Ticket ticket;
};
Guested guest(std::uint32_t ms, std::atomic<bool>& go, std::atomic<std::uint32_t>& events) {
  const int before = Guest::begun;
  const Task t =
      light::go<Guest, room, std::uint32_t, std::atomic<bool>*, std::atomic<std::uint32_t>*>(
          stack, ms, &go, &events)
          .val();
  await([&] { return Guest::begun != before; }, "a task does not run");
  return {t, Guest::last};
}
void parked(const Guested& g) {
  await([&] { return task::how(*g.ticket.w) == task::How::Parked; }, "the task is not put aside");
}
// Who wakes comes so late that the wait is over, the task has ended, and another
// waits in its memory.
void late_for_another_task() {
  std::atomic<std::uint32_t> first = 0;
  std::atomic<std::uint32_t> second = 0;
  const Guested a = guest(20, now, first);
  gates[0].set("claim");
  bool woke = true;
  std::thread other([&] { woke = task::wake(a.ticket); });
  gates[0].arrived("no one wakes");
  join(a.task);
  const Guested b = guest(long_ms, now, second);
  check(b.ticket.w == a.ticket.w && b.ticket.number != a.ticket.number, "not the same memory");
  parked(b);
  gates[0].open = true;
  other.join();
  std::this_thread::sleep_for(10ms);
  check(!woke && second == 0, "the next task was woken");
  check(task::wake(b.ticket) && !task::wake(b.ticket), "a wait was not woken once");
  join(b.task);
  check(first == 100 && second == 1, "a task was woken by the wrong one");
}

// The same for a thread, whose next wait it is.
void late_for_another_wait() {
  task::Sleeper& me = task::sleeper();
  const task::Ticket a = task::open(me);
  gates[0].set("claim");
  bool woke = true;
  std::thread other([&] { woke = task::wake(a); });
  gates[0].arrived("no one wakes");
  check(!task::sleep(me, a, task::deadline(5)), "woken by no one");
  const task::Ticket b = task::open(me);
  std::thread opens([&] {
    await([&] { return task::how(me) == task::How::Parked; }, "the thread does not sleep");
    gates[0].open = true;
  });
  check(!task::sleep(me, b, task::deadline(200)), "the next wait was woken");
  opens.join();
  other.join();
  check(!woke, "a wait that was over was woken");
}

// The ticket is woken before its waiter parks.
void woken_before_it_parks() {
  std::atomic<std::uint32_t> n = 0;
  std::atomic<bool> go = false;
  const Guested a = guest(long_ms, go, n);
  check(task::wake(a.ticket), "a wait that began was not woken");
  go = true;
  join(a.task);
  check(n == 1, "the task was not woken by the event");
  once();
  task::Sleeper& me = task::sleeper();
  const task::Ticket b = task::open(me);
  check(task::wake(b), "a wait that began was not woken");
  check(task::sleep(me, b, task::deadline(long_ms)), "the thread was not woken by the event");
}

// Many are woken at once: all of them run, and one worker at most is woken for
// them by who wakes them.
void many_at_once() {
  quiet();
  std::atomic<std::uint32_t> n = 0;
  std::vector<task::Ticket> tickets;
  std::vector<Task> tasks;
  for (int i = 0; i < 300; ++i) {
    const Guested g = guest(long_ms, now, n);
    parked(g);
    tickets.push_back(g.ticket);
    tasks.push_back(g.task);
  }
  quiet();
  gates[0].set("up");
  task::wake(tickets.data(), tickets.size());
  gates[0].arrived("no worker was woken");
  check(idle() == light::sched().n - 1, "more than one worker was woken");
  gates[0].open = true;
  for (const Task t : tasks) join(t);
  check(n == 300, "a task was not woken by its event");
}

// Busy gives way again and again.
struct Busy : light::Frame {
  std::atomic<bool>* until;
  Busy(Frame* up, std::atomic<bool>* u) : Frame(up, &run_, nowhere), until(u) {}
  static bool run_(Frame* f) {
    if (static_cast<Busy*>(f)->until->load()) return true;
    light::give_way(f);
    return false;
  }
};

// A task that always goes on gives way to the others.
void gives_way() {
  std::atomic<bool> stop = false;
  std::vector<Task> all;
  for (std::uint32_t i = 0; i < light::workers(); ++i)
    all.push_back(light::go<Busy, room, std::atomic<bool>*>(stack, &stop).val());
  const Numbers c = chan();
  const Task t = take(c, long_ms, sum, failed);
  send(c, 7);
  check(task::join(t, 3000).ok(), "a task got no turn");
  stop = true;
  for (const Task b : all) join(b);
  once();
}

// Joiner joins tasks that have all ended, so that no join has to wait.
struct Joiner : light::Frame {
  const std::vector<Task>* all;
  const std::atomic<std::uint32_t>* other;
  std::size_t i = 0;
  bz::Res<bz::Unit, bz::TaskError_> r;
  Joiner(Frame* up, const std::vector<Task>* a, const std::atomic<std::uint32_t>* o)
      : Frame(up, &run_, nowhere), all(a), other(o) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Joiner*>(f);
    for (; h->i < h->all->size(); ++h->i) {
      if (!light::join(h, (*h->all)[h->i], h->r)) return false;
      check(h->r.ok(), "a task that ended was not joined");
    }
    check(h->other->load() == 1, "a task that joins many keeps its worker");
    return true;
  }
};

// So does one that joins many tasks and never has to wait. It and another are queued
// while the worker is busy, so that the worker takes both at once.
void gives_way_at_joins() {
  if (light::workers() != 1) return;  // another would run the other task
  std::atomic<std::uint32_t> ended = 0;
  std::atomic<std::uint32_t> other = 0;
  std::vector<Task> all;
  for (std::uint32_t i = 0; i < 300; ++i)
    all.push_back(light::go<Counts, room, std::atomic<std::uint32_t>*>(stack, &ended).val());
  await([] { return task::running(0) == 0; }, "a task does not end");
  std::atomic<bool> go = false;
  const Task busy = later(go, {}, 0);
  using Many = const std::vector<Task>*;
  using Count = const std::atomic<std::uint32_t>*;
  const Task t = light::go<Joiner, room, Many, Count>(stack, &all, &other).val();
  const Task u = light::go<Counts, room, std::atomic<std::uint32_t>*>(stack, &other).val();
  go = true;
  join(busy);
  join(t);
  join(u);
}

// ---------------------------------------------------------------- other places

// Two sources that are nothing but condition variables.
struct Fake {
  std::mutex m;
  std::condition_variable cv;
  bool taken = false;
  bool kick = false;
  bool event = false;
  std::atomic<bool> sleeps = false;
  std::atomic<int> roused = 0;
  task::Ticket whose;
};
Fake fakes[2];

const light::Elsewhere elsewhere{
    .take =
        [](std::uint32_t& k) {
          for (k = 0; k < 2; ++k) {
            const std::scoped_lock g(fakes[k].m);
            if (!std::exchange(fakes[k].taken, true)) return true;
          }
          return false;
        },
    .sleep =
        [](std::uint32_t k, std::uint64_t until) {
          Fake& f = fakes[k];
          std::unique_lock g(f.m);
          f.sleeps = true;
          const auto done = [&f] { return f.kick || f.event; };
          if (until == light::never)
            f.cv.wait(g, done);
          else
            f.cv.wait_until(g, task::clock::time_point(std::chrono::milliseconds(until)), done);
          f.sleeps = false;
          f.kick = false;
          return f.event;
        },
    .leave =
        [](std::uint32_t k) {
          Fake& f = fakes[k];
          task::Ticket t;
          {
            const std::scoped_lock g(f.m);
            f.taken = false;
            if (std::exchange(f.event, false)) t = std::exchange(f.whose, {});
          }
          if (t.w != nullptr) task::wake(t);
        },
    .rouse =
        [](std::uint32_t k) {
          Fake& f = fakes[k];
          const std::scoped_lock g(f.m);
          ++f.roused;
          f.kick = true;
          f.cv.notify_one();
        },
    .look = [](bool) { return false; },
    .left_alone =
        [] {
          for (Fake& f : fakes) {
            task::Ticket t;
            {
              const std::scoped_lock g(f.m);
              if (!f.taken && std::exchange(f.event, false)) t = std::exchange(f.whose, {});
            }
            if (t.w != nullptr) task::wake(t);
          }
        },
};

void event(std::uint32_t k, task::Ticket t) {
  const std::scoped_lock g(fakes[k].m);
  fakes[k].event = true;
  fakes[k].whose = t;
  fakes[k].cv.notify_one();
}

// The workers sleep in the sources, as many as there are: an event wakes a task,
// and who queues one wakes the worker where it is.
void asleep_elsewhere() {
  light::sched().elsewhere = &elsewhere;
  const std::uint32_t n = std::min(light::workers(), 2U);
  const auto all = [&] {
    quiet();
    await([&] { return fakes[0].sleeps && (n < 2 || fakes[1].sleeps); },
          "the workers do not sleep in the sources");
  };
  for (int i = 0; i < 50; ++i) {
    all();
    std::atomic<std::uint32_t> events = 0;
    const Guested g = guest(long_ms, now, events);
    parked(g);
    all();
    event(static_cast<std::uint32_t>(i) % n, g.ticket);
    join(g.task);
    check(events == 1, "the event is lost");
    const Numbers c = chan();
    const Task t = take(c, i % 2 == 0 ? long_ms : 2, sum, failed);
    if (i % 2 == 0) send(c, 7);
    join(t);
    task::close(c);
  }
  check(sum == 175 && failed == 25, "a task was not woken as it should be");
  check(fakes[0].roused + fakes[1].roused >= 50, "no worker was woken in a source");
}

// A worker comes back from its source by itself, and before it says so another
// wakes it.
void woken_while_it_comes_back() {
  if (light::workers() != 1) return;
  light::sched().elsewhere = &elsewhere;
  quiet();
  await([] { return fakes[0].sleeps.load(); }, "the worker does not sleep in the source");
  gates[0].set("back");
  event(0, {});
  gates[0].arrived("the event wakes no one");
  const Numbers c = chan();
  const Task t = take(c, long_ms, sum, failed);  // wakes it
  check(light::sched().search == 1, "the worker was not woken");
  gates[0].open = true;
  send(c, 7);
  join(t);
  quiet();
}

// A worker has said that it sleeps, and before it looks a last time another wakes
// it.
void woken_before_it_sleeps() {
  if (light::workers() != 1) return;
  quiet();
  const Numbers c = chan();
  gates[0].set("nap");
  join(later(now, c, 0));
  gates[0].arrived("the worker does not go to sleep");
  const Task t = take(c, long_ms, sum, failed);  // wakes it
  check(light::sched().search == 1, "the worker was not woken");
  gates[0].open = true;
  send(c, 7);
  join(t);
  quiet();
}

// ---------------------------------------------------------------- the watcher

// Small only says that it ran.
struct Small : light::Frame {
  std::atomic<std::uint32_t>* ran;
  Small(Frame* up, std::atomic<std::uint32_t>* n) : Frame(up, &run_, nowhere), ran(n) {}
  static bool run_(Frame* f) {
    ++*static_cast<Small*>(f)->ran;
    return true;
  }
};

// Parent starts a child on its own worker and then holds it until the child ran.
struct Parent : light::Frame {
  std::atomic<std::uint32_t>* events;
  std::uint32_t children;
  Parent(Frame* up, std::atomic<std::uint32_t>* e, std::uint32_t n)
      : Frame(up, &run_, nowhere), events(e), children(n) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Parent*>(f);
    for (std::uint32_t i = 0; i < h->children; ++i)
      check(light::go<Small, room, std::atomic<std::uint32_t>*>(stack, h->events).ok(),
            "a task could not start");
    const auto end = std::chrono::steady_clock::now() + 5s;
    while (h->events->load() != h->children) {
      check(std::chrono::steady_clock::now() < end,
            "a task waits behind one that holds its worker");
      std::this_thread::sleep_for(100us);
    }
    return true;
  }
};
void parent(std::uint32_t children) {
  std::atomic<std::uint32_t> events = 0;
  const Task t =
      light::go<Parent, room, std::atomic<std::uint32_t>*, std::uint32_t>(stack, &events, children)
          .val();
  join(t);
}

// A worker wakes no other for the little it has queued, and then one task holds
// it: the watcher hands on the rest. Twice, so that the watcher has rested.
void queue_of_a_held_worker() {
  if (light::workers() < 2) return;
  light::sched().watched = true;
  light::sched().wake_after = 1'000'000'000'000;
  for (int i = 0; i < 2; ++i) {
    parent(1);
    parent(40);
    // The others are never without a task, and so take none from it.
    std::atomic<bool> stop = false;
    std::vector<Task> all;
    for (std::uint32_t k = 0; k < 4 * light::workers(); ++k)
      all.push_back(light::go<Busy, room, std::atomic<bool>*>(stack, &stop).val());
    parent(1);
    stop = true;
    for (const Task t : all) join(t);
    await([] { return light::sched().resting.load(); }, "the watcher does not rest");
  }
}

// Work of more than a millisecond wakes another at once, with no watcher to do it.
void much_work_wakes_another() {
  if (light::workers() < 2) return;
  light::sched().wake_after = 1'000'000;
  quiet();
  light::sched().watched = true;  // though there is none
  parent(40);
}

// The watcher is about to rest, and has said so, when a worker wakes.
void woken_while_the_watcher_goes_to_rest() {
  if (light::workers() < 2) return;
  light::sched().watched = true;
  light::sched().wake_after = 1'000'000'000'000;
  gates[0].set("rest");
  join(later(now, chan(), 0));
  gates[0].arrived("the watcher does not rest");
  std::thread other([] { parent(1); });
  std::this_thread::sleep_for(5ms);
  gates[0].open = true;
  other.join();
}

// Every worker is held by a task. The deadline in the wheel of one is seen, and so
// is an event in a source that no one asks; the tasks run once a worker is free.
void all_workers_held() {
  light::sched().watched = true;
  light::sched().elsewhere = &elsewhere;
  std::atomic<std::uint32_t> events = 0;
  std::atomic<bool> leave = false;
  const Guested late = guest(300, now, events);
  parked(late);
  const Guested early = guest(long_ms, now, events);
  parked(early);
  std::vector<Task> all;
  for (std::uint32_t i = 0; i < light::workers(); ++i) all.push_back(later(leave, chan(), 0));
  light::sched().most = light::sched().n;  // and no other thread may start
  event(1, early.ticket);
  await([&] { return task::how(*early.ticket.w) == task::How::Event; }, "an event was not seen");
  await([&] { return task::how(*late.ticket.w) == task::How::Late; }, "a deadline was not seen");
  leave = true;
  for (const Task t : all) join(t);
  join(late.task);
  join(early.task);
  check(events == 101, "a task was not woken as it should be");
}

// The checker lets a task be joined once. If it is wrong the runtime says so, and does
// not wait for the task that has the slot by now, or take it away. A child tries it,
// before this program has a second thread.
void joined_twice() {
  using Case = void (*)();
  const Case cases[] = {
      [] {  // its slot is free
        const Task t = task::go(stack, [] {}).val();
        join(t);
        (void)task::join(t, 50);
      },
      [] {  // another task has it
        const Numbers c = chan();
        const Task t = take(c, 1, sum, failed);
        join(t);
        const Task u = take(c, long_ms, sum, failed);
        check(u.slot == t.slot, "a slot was not used again");
        (void)task::join(t, 50);
      },
      [] {  // it was left to itself
        const Task t = take(chan(), long_ms, sum, failed);
        check(!task::join(t, 1).ok(), "the join does not time out");
        (void)task::join(t, 50);
      },
      [] {  // another group has its memory
        auto g = task::group<2>();
        check(task::join(g, long_ms).ok(), "an empty group was not joined");
        auto h = task::group<2>();
        check(g.g == h.g, "a group was not used again");
        (void)task::join(g, 50);
      },
  };
  for (const Case one : cases) {
    int said[2];
    check(::pipe(said) == 0, "no pipe");
    const pid_t child = ::fork();
    if (child == 0) {
      ::dup2(said[1], 2);
      std::signal(SIGABRT, [](int) { ::_exit(3); });  // no report of a crash
      one();
      ::_exit(0);
    }
    ::close(said[1]);
    std::string all;
    char some[256];
    for (ssize_t n = 0; (n = ::read(said[0], some, sizeof some)) > 0;)
      all.append(some, static_cast<std::size_t>(n));
    ::close(said[0]);
    int how = 0;
    check(::waitpid(child, &how, 0) == child, "no child");
    check(WIFEXITED(how) && WEXITSTATUS(how) == 3 &&
              all.find("a task is joined twice") != std::string::npos,
          "a second join was not noticed");
  }
}

// ---------------------------------------------------------------- spare threads

// Those without a post wait to take over, and all the others have one.
void posts() {
  auto& s = light::sched();
  std::uint32_t relieved = 0;
  for (std::uint32_t i = 0; i < s.n; ++i)
    if (s.workers[i].relieved) ++relieved;
  std::uint32_t waiting = 0;
  const std::scoped_lock g(s.beds);
  for (const light::Worker* w = s.spare; w != nullptr; w = w->under) ++waiting;
  check(s.n - relieved == light::workers(), "a worker has no post, or one too many has");
  check(waiting == relieved, "a relieved worker did not leave");
}

// Every worker is held: another thread runs the tasks meanwhile. The one it took over
// from leaves after its task, and is the next to take over.
void spare_takes_over() {
  auto& s = light::sched();
  s.watched = true;
  for (int i = 0; i < 3; ++i) {
    std::atomic<bool> leave = false;
    std::vector<Task> all;
    for (std::uint32_t k = 0; k < light::workers(); ++k) all.push_back(later(leave, chan(), 0));
    for (int k = 0; k < 20; ++k) {
      const Numbers c = chan();
      const Task t = take(c, long_ms, sum, failed);
      send(c, 1);
      join(t);
      task::close(c);
    }
    check(s.n > light::workers(), "a task ran, and no worker was free");
    gates[0].set("empty", true);  // the watcher is through with who it relieved
    gates[0].arrived("the watcher does not look at who is held");
    leave = true;
    for (const Task t : all) join(t);
    quiet();
    posts();
    gates[0].open = true;
    s.most = s.n;  // from here on only those there are
  }
  check(sum == 60, "a task did not run");
}

// Leaver holds its worker until it is let go, and then leaves a child in its queue.
struct Leaver : light::Frame {
  std::atomic<bool>* go;
  std::atomic<light::Worker*>* on;
  std::atomic<std::uint32_t>* ran;
  Leaver(Frame* up, std::atomic<bool>* g, std::atomic<light::Worker*>* w,
         std::atomic<std::uint32_t>* n)
      : Frame(up, &run_, nowhere), go(g), on(w), ran(n) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Leaver*>(f);
    *h->on = light::self();
    while (!h->go->load()) std::this_thread::sleep_for(50us);
    check(light::go<Small, room, std::atomic<std::uint32_t>*>(stack, h->ran).ok(),
          "a task could not start");
    return true;
  }
};

// A relieved worker leaves with a task in its queue, and wakes no one for the little
// it has. Those with a post sleep, or are never without a task of their own.
void leaves_a_task(bool busy) {
  auto& s = light::sched();
  quiet();
  s.watched = true;  // though there is none
  s.wake_after = 1'000'000'000'000;
  std::atomic<bool> leave = false;
  std::atomic<bool> stop = false;
  std::atomic<light::Worker*> on = nullptr;
  std::atomic<std::uint32_t> ran = 0;
  std::vector<Task> all;
  for (std::uint32_t k = 1; k < light::workers(); ++k) all.push_back(later(stop, chan(), 0));
  const Task t = light::go<Leaver, room, std::atomic<bool>*, std::atomic<light::Worker*>*,
                           std::atomic<std::uint32_t>*>(stack, &leave, &on, &ran)
                     .val();
  await([&] { return on.load() != nullptr; }, "a task does not run");
  check(light::relieve(*on), "no other thread takes over");
  if (busy)
    all.push_back(light::go<Busy, room, std::atomic<bool>*>(stack, &stop).val());
  else
    await(
        [&s] {
          const std::scoped_lock g(s.beds);
          return s.asleep != nullptr;
        },
        "the other thread does not rest");
  std::this_thread::sleep_for(2ms);
  leave = true;
  join(t);
  await([&] { return ran == 1; }, "a task was left in the queue of who has no post");
  stop = true;
  for (const Task b : all) join(b);
  await([&] { return light::all_rest() && s.search == 0; }, "the workers do not sleep");
  posts();
}
void leaves_a_task_to_a_sleeper() { leaves_a_task(false); }
void leaves_a_task_to_the_busy() { leaves_a_task(true); }

// A worker takes its part of the shared queue, whose first task holds it, and is
// relieved. That part is as large with a thread in reserve. None of it is lost: with
// those that have a post never without a task, it is there for them once the worker
// leaves.
void leaves_a_batch() {
  auto& s = light::sched();
  leaves_a_task(false);
  check(s.spares != 0, "no thread is in reserve");
  std::atomic<bool> stop = false;
  std::atomic<bool> first = false;
  std::vector<Task> all;
  for (std::uint32_t k = 1; k < light::workers(); ++k) all.push_back(later(stop, chan(), 0));
  all.push_back(later(first, chan(), 0));
  await([&] { return idle() == s.n - light::workers(); }, "a task does not run");
  await([&] { return s.search == 0; }, "a worker searches for ever");
  std::atomic<bool> leave = false;
  std::atomic<light::Worker*> on = nullptr;
  std::atomic<std::uint32_t> ran = 0;
  all.push_back(light::go<Leaver, room, std::atomic<bool>*, std::atomic<light::Worker*>*,
                          std::atomic<std::uint32_t>*>(stack, &leave, &on, &ran)
                    .val());
  for (int i = 0; i < 40; ++i)
    all.push_back(light::go<Small, room, std::atomic<std::uint32_t>*>(stack, &ran).val());
  first = true;
  await([&] { return on.load() != nullptr; }, "a task does not run");
  light::Worker& w = *on;
  check(w.tail - w.head == std::min(40U, 41 / light::workers()),
        "a worker takes less than its part of the shared queue");
  check(light::relieve(w), "no other thread takes over");
  all.push_back(light::go<Busy, room, std::atomic<bool>*>(stack, &stop).val());
  leave = true;
  await([&] { return ran == 41; }, "a batch was left in the queue of who has no post");
  stop = true;
  for (const Task t : all) join(t);
  await([&] { return light::all_rest() && s.search == 0; }, "the workers do not sleep");
  posts();
}

// The task had ended when its worker was relieved, and the worker is about to sleep.
// A wake that it gets is passed on.
void relieved_too_late() {
  auto& s = light::sched();
  quiet();
  std::atomic<bool> stop = false;
  std::vector<Task> all;
  for (std::uint32_t k = 1; k < light::workers(); ++k) all.push_back(later(stop, chan(), 0));
  std::atomic<bool> leave = false;
  std::atomic<light::Worker*> on = nullptr;
  std::atomic<std::uint32_t> ran = 0;
  const Task t = light::go<Leaver, room, std::atomic<bool>*, std::atomic<light::Worker*>*,
                           std::atomic<std::uint32_t>*>(stack, &leave, &on, &ran)
                     .val();
  await([&] { return on.load() != nullptr; }, "a task does not run");
  gates[0].set("bored");
  leave = true;
  join(t);
  gates[0].arrived("the worker does not go to sleep");
  check(light::relieve(*on), "no other thread takes over");
  gates[0].open = true;
  for (int i = 0; i < 20; ++i) {
    const Numbers c = chan();
    const Task one = take(c, long_ms, sum, failed);
    send(c, 1);
    join(one);
    task::close(c);
    std::this_thread::sleep_for(1ms);
  }
  stop = true;
  for (const Task b : all) join(b);
  await([&] { return light::all_rest() && s.search == 0; }, "the workers do not sleep");
  check(sum == 20 && ran == 1, "a wake was lost with who has no post");
  posts();
}

// ---------------------------------------------------------------- heavy f(x) within

// Mine is a number that has one owner. It counts how many there are.
struct Mine {
  static inline std::atomic<int> alive = 0;
  std::uint32_t v = 0;
  bool own = false;
  Mine() = default;
  explicit Mine(std::uint32_t n) : v(n), own(true) { ++alive; }
  Mine(Mine&& o) noexcept : v(o.v), own(std::exchange(o.own, false)) {}
  Mine& operator=(Mine&& o) noexcept {
    std::swap(v, o.v);
    std::swap(own, o.own);
    return *this;
  }
  Mine(const Mine&) = delete;
  Mine& operator=(const Mine&) = delete;
  ~Mine() {
    if (own) --alive;
  }
};
using Got = bz::Res<Mine, bz::TaskError_>;

// held is a call of a function that takes a Mine, waits until it is let go, and gives
// another with one more in it.
task::Heavy<Mine> held(std::atomic<bool>& go, std::atomic<int>& ran, std::uint32_t n) {
  return task::heavy<Mine>(stack, "held",
                           [&go, &ran, a = Mine(n)](std::optional<Mine>& to) mutable {
                             const Mine mine = std::move(a);
                             ++ran;
                             while (!go.load()) std::this_thread::sleep_for(50us);
                             to.emplace(mine.v + 1);
                           });
}

// Asks makes one call and notes what came of it: more than 1 is the number, less is
// what failed.
constexpr std::uint32_t timed_out = 1;
constexpr std::uint32_t was_full = 0;
constexpr std::uint32_t none_yet = 77777;
std::uint32_t code(Got& r) {
  if (r.ok()) return r.val().v;
  return r.err() == bz::TaskError_::Full_ ? was_full : timed_out;
}
struct Asks : light::Frame {
  task::Heavy<Mine> h;
  std::uint32_t ms;
  std::atomic<std::uint32_t>* got;
  Got r;
  Asks(Frame* up, task::Heavy<Mine> c, std::uint32_t m, std::atomic<std::uint32_t>* g)
      : Frame(up, &run_, nowhere), h(c), ms(m), got(g) {}
  static bool run_(Frame* f) {
    auto* a = static_cast<Asks*>(f);
    if (a->s == 0) {
      light::until(a, a->ms);
      a->s = 1;
    }
    if (!light::heavy(a, a->h, a->r)) return false;
    *a->got = code(a->r);
    a->r = {};
    return true;
  }
};

// Asker makes a call in a light task or in a thread.
struct Asker {
  std::atomic<std::uint32_t> got = none_yet;
  std::optional<Task> task;
  std::thread thread;
  Asker(bool in_light, task::Heavy<Mine> h, std::uint32_t ms) {
    if (in_light)
      task = light::go<Asks, room, task::Heavy<Mine>, std::uint32_t, std::atomic<std::uint32_t>*>(
                 stack, h, ms, &got)
                 .val();
    else
      thread = std::thread([this, h, ms] {
        auto r = task::call(h, ms);
        got = code(r);
      });
  }
  std::uint32_t end() {
    if (task)
      join(*task);
    else
      thread.join();
    return got;
  }
};

// all_free checks that nothing is left of the calls: every slot is free, every number
// was dropped once, and no more threads were made than there are slots.
void all_free() {
  await([] { return task::running(0) == 0; }, "a call does not end");
  await([] { return Mine::alive == 0; }, "a value was not dropped, or twice");
  auto& f = task::tasks().free;
  const std::scoped_lock g(f.m);
  check(f.len == BZ_TASK_MAX, "a slot was lost");
  check(unused<task::Hand>() <= BZ_TASK_MAX, "more threads than task_max");
}

// The call has ended when its caller is about to be put aside.
void answered_before_parked(bool in_light) {
  std::atomic<bool> go = false;
  std::atomic<int> ran = 0;
  gates[0].set("list");
  Asker a(in_light, held(go, ran, 5), long_ms);
  gates[0].arrived("the caller does not wait");
  go = true;
  await([] { return task::running(0) == (light::sched().started ? 1 : 0); },
        "the call does not end");
  gates[0].open = true;
  check(a.end() == 6, "a result was lost");
  all_free();
}
void answered_before_light_parked() { answered_before_parked(true); }
void answered_before_thread_sleeps() { answered_before_parked(false); }

// It ends once its caller sleeps.
void answered_after_parked() {
  for (const bool in_light : {true, false}) {
    std::atomic<bool> go = false;
    std::atomic<int> ran = 0;
    Asker a(in_light, held(go, ran, 5), long_ms);
    await([&] { return ran == 1; }, "the call does not run");
    std::this_thread::sleep_for(5ms);
    go = true;
    check(a.end() == 6, "a result was lost");
    all_free();
  }
}

// The deadline has passed, and the call ends before its caller has left it: it has its
// result.
void answered_at_the_deadline() {
  for (const bool in_light : {true, false}) {
    std::atomic<bool> go = false;
    std::atomic<int> ran = 0;
    gates[0].set("abandon");
    Asker a(in_light, held(go, ran, 5), 5);
    gates[0].arrived("the deadline does not pass");
    go = true;
    await([&] { return task::running(0) == (in_light ? 1 : 0); }, "the call does not end");
    gates[0].open = true;
    check(a.end() == 6, "a result that was there was left");
    all_free();
  }
}

// It ends after its caller went on: its thread drops the result, and is free again.
void answered_after_the_deadline() {
  for (const bool in_light : {true, false}) {
    std::atomic<bool> go = false;
    std::atomic<int> ran = 0;
    Asker a(in_light, held(go, ran, 5), 5);
    check(a.end() == timed_out, "no deadline passed");
    // A light task leaves the count only after it has woken who joins it.
    await([] { return task::running(0) == 1; }, "the call was not left to its thread");
    go = true;
    all_free();
  }
}

// Every thread is busy.
struct AllBusy {
  std::atomic<bool> go = false;
  std::atomic<bool> one = false;
  std::atomic<int> ran = 0;
  std::vector<std::unique_ptr<Asker>> all;
  AllBusy() {
    for (int i = 0; i < BZ_TASK_MAX; ++i)
      all.push_back(std::make_unique<Asker>(false, held(i == 0 ? one : go, ran, 5), long_ms));
    await([this] { return ran == BZ_TASK_MAX; }, "a call does not run");
  }
  void end() {
    one = true;
    go = true;
    for (auto& a : all) check(a->end() == 6, "a result was lost");
    all_free();
  }
};

// Who waits for a thread has the next that is free, before who comes later.
void waits_for_a_thread() {
  for (const bool in_light : {true, false}) {
    AllBusy busy;
    std::atomic<bool> go = false;
    std::atomic<int> ran = 0;
    Asker a(in_light, held(go, ran, 7), long_ms);
    auto& f = task::tasks().free;
    await(
        [&f] {
          const std::scoped_lock g(f.m);
          return f.lines[0].first != nullptr;
        },
        "the caller waits for no thread");
    gates[0].set("claimed");  // it is woken, and has not taken its slot
    busy.one = true;
    gates[0].arrived("no one is given the thread");
    std::uint32_t slot = 0;
    std::thread later([&] { check(!task::tasks().take(slot, false), "a thread was given twice"); });
    std::this_thread::sleep_for(2ms);
    gates[0].open = true;
    later.join();
    await([&] { return ran == 1; }, "who was given a thread does not run");
    go = true;
    check(a.end() == 8, "a result was lost");
    busy.end();
  }
}

// None comes free in time: the function never runs, and what it was given is dropped.
void no_thread_in_time() {
  for (const bool in_light : {true, false}) {
    AllBusy busy;
    std::atomic<int> ran = 0;
    Asker a(in_light, held(busy.go, ran, 7), 5);
    check(a.end() == was_full && ran == 0, "a call did not fail with Full");
    check(Mine::alive == BZ_TASK_MAX, "what a call was given was not dropped");
    busy.end();
  }
}

// One comes free as the deadline of who waits for it passes: it is not lost.
void free_at_the_deadline() {
  for (const bool in_light : {true, false}) {
    AllBusy busy;
    std::atomic<int> ran = 0;
    gates[0].set("give");  // the one that is free has looked at no one yet
    busy.one = true;
    gates[0].arrived("no thread comes free");
    Asker a(in_light, held(busy.go, ran, 7), 300);
    const task::Waiter* who = nullptr;
    auto& f = task::tasks().free;
    await(
        [&] {
          const std::scoped_lock g(f.m);
          if (f.lines[0].first != nullptr) who = f.lines[0].first->t.w;
          return who != nullptr;
        },
        "the caller waits for no thread");
    gates[1].set("claim");
    gates[0].open = true;
    gates[1].arrived("no one is woken");
    await([&] { return task::how(*who) == task::How::Late; }, "the deadline does not pass");
    gates[1].open = true;
    busy.go = true;
    const std::uint32_t got = a.end();
    check(got == 8 || got == timed_out || got == was_full, "a call gave something else");
    if (got == was_full)
      check(ran == 0, "a call that failed with Full ran");
    else
      await([&] { return ran == 1; }, "a call that did not fail with Full never ran");
    busy.end();
  }
}

// What a function was given and did not take is released on its thread, not by the
// caller: that may take long.
void arguments_go_on_the_thread() {
  struct Where {
    std::atomic<std::thread::id>* at;
    explicit Where(std::atomic<std::thread::id>* p) : at(p) {}
    Where(Where&& o) noexcept : at(std::exchange(o.at, nullptr)) {}
    Where(const Where&) = delete;
    Where& operator=(const Where&) = delete;
    Where& operator=(Where&&) = delete;
    ~Where() {
      if (at != nullptr) *at = std::this_thread::get_id();
    }
  };
  for (const bool in_light : {true, false}) {
    std::atomic<std::thread::id> ran;
    std::atomic<std::thread::id> released;
    Asker a(in_light,
            task::heavy<Mine>(stack, "where",
                              [&ran, w = Where(&released)](std::optional<Mine>& to) {
                                ran = std::this_thread::get_id();
                                to.emplace(3);
                              }),
            long_ms);
    check(a.end() == 3, "a result was lost");
    check(ran.load() == released.load(), "the caller released what a call was given");
    all_free();
  }
}

// A call after another has the same thread.
void threads_are_kept() {
  std::atomic<bool> go = true;
  std::atomic<int> ran = 0;
  for (std::uint32_t i = 2; i < 200; ++i) {
    Asker a(i % 2 == 0, held(go, ran, i), long_ms);
    check(a.end() == i + 1, "a result was lost");
  }
  all_free();
  check(unused<task::Hand>() == 1, "a call made a new thread though one was free");
}

// The watcher takes what a worker has queued while that worker takes from it, and
// a thief.
void handed_on_and_taken() {
  auto owner = std::make_unique<light::Worker>();
  std::vector<light::Head> heads(600);
  std::vector<int> seen(heads.size());
  const auto ran = [&](light::Head* h) { ++seen[static_cast<std::size_t>(h - heads.data())]; };
  std::size_t next = 0;
  for (; next < 200; ++next) light::put(*owner, &heads[next]);
  gates[0].set("empty");
  std::thread other([&] { light::hand_on(*owner); });
  gates[0].arrived("nothing is handed on");
  for (int i = 0; i < 150; ++i) ran(light::pop(*owner));
  for (; next < heads.size(); ++next) light::put(*owner, &heads[next]);
  gates[0].open = true;
  other.join();
  check(light::pop(*owner) == nullptr, "something was left");
  light::sched().posts = light::sched().n = 1;  // no worker was started
  while (light::Head* h = light::batch(*owner)) {
    ran(h);
    while ((h = light::pop(*owner)) != nullptr) ran(h);
  }
  for (const int n : seen) check(n == 1, "a task ran twice, or never");
}

// A thief takes half of a full queue whose owner is about to send some of it back.
void sent_back_and_taken() {
  auto owner = std::make_unique<light::Worker>();
  auto thief = std::make_unique<light::Worker>();
  std::vector<light::Head> heads(257);
  std::vector<int> seen(heads.size());
  const auto ran = [&](light::Head* h) { ++seen[static_cast<std::size_t>(h - heads.data())]; };
  for (std::size_t i = 0; i < 256; ++i) light::put(*owner, &heads[i]);
  gates[0].set("empty");
  std::thread other([&] { light::put(*owner, &heads[256]); });
  gates[0].arrived("a full queue sends nothing back");
  if (light::Head* h = light::steal(*thief, *owner, false); h != nullptr) ran(h);
  gates[0].open = true;
  other.join();
  light::sched().posts = light::sched().n = 1;  // no worker was started
  while (light::Head* h = light::pop(*owner)) ran(h);
  while (light::Head* h = light::pop(*thief)) ran(h);
  while (light::Head* h = light::batch(*owner)) {
    ran(h);
    while ((h = light::pop(*owner)) != nullptr) ran(h);
  }
  for (const int n : seen) check(n == 1, "a task ran twice, or never");
}

// The wheel against a plain list, with a clock that jumps.
void wheel() {
  light::Wheel w;
  std::vector<light::Head> heads(3000);
  std::uint64_t x = 88172645463325252U;
  const auto random = [&] {
    x ^= x << 13;
    x ^= x >> 7;
    x ^= x << 17;
    return x;
  };
  std::uint64_t now = light::in_ms(task::clock::now());
  std::vector<std::uint64_t> due(heads.size());
  for (int turn = 0; turn < 4000; ++turn) {
    for (int k = 0; k < 4; ++k) {
      const std::size_t i = random() % heads.size();
      light::Timer& t = heads[i].timer;
      if (due[i] != 0 && random() % 2 == 0) {
        w.remove(t);
        due[i] = 0;
      } else {  // a wait, or the next, for which it may lie there already
        constexpr std::uint64_t spans[] = {50, 5000, 300000, 3600000};
        due[i] = now + 1 + random() % spans[random() % 4];
        t.due = due[i];
        t.number = task::open(heads[i]).number;
        if (t.when > due[i]) w.add(t, due[i]);
      }
    }
    std::uint64_t first = light::never;
    for (const std::uint64_t d : due)
      if (d != 0) first = std::min(first, d);
    check(w.soonest.load() <= first, "the wheel would sleep past a deadline");
    now += turn % 50 == 0 ? random() % 400000 : random() % 40;
    {
      task::Wakes wk;
      w.pass(now, wk);
    }
    for (std::size_t i = 0; i < heads.size(); ++i) {
      if (due[i] == 0) continue;
      check((task::how(heads[i]) == task::How::Late) == (due[i] <= now),
            "a deadline passed early or late");
      if (due[i] <= now) due[i] = 0;
    }
  }
}

// ---------------------------------------------------------------- the turns of many

// Turns counts how often each of many tasks runs, which are all ready again at once.
struct Turns {
  std::atomic<bool> counts = false;
  std::atomic<std::uint64_t> all = 0;  // turns of all tasks
  std::uint64_t most = 0;              // when to stop
  std::uint64_t longest = 0;           // the most turns of others between two of one
  std::vector<std::uint64_t> last;     // of each, the turn it had last

  // turn is one of task i, and false when it was the last.
  bool turn(std::size_t i) {
    if (!counts) return true;
    const std::uint64_t now = ++all;
    longest = std::max(longest, now - last[i]);
    last[i] = now;
    return now < most;
  }
};
Turns* turns = nullptr;
std::mutex asking;
std::vector<task::Ticket> asked;  // who waits for the source; an idle worker looks too

// Again gives way each turn, or waits for a source that has something for it as soon
// as it is asked.
struct Again : light::Frame {
  std::uint32_t i;
  bool waits;
  Again(Frame* up, std::uint32_t n, bool w) : Frame(up, &run_, nowhere), i(n), waits(w) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Again*>(f);
    light::settle(h->task);
    if (!turns->turn(h->i)) return true;
    if (!h->waits) {
      light::give_way(h);
      return false;
    }
    const task::Ticket t = light::ticket(h);
    {
      const std::scoped_lock g(asking);
      asked.push_back(t);
    }
    light::aside(h, t, task::deadline(long_ms));
    return false;
  }
};

// With one worker and more tasks than its queue holds, none waits for much more than
// one turn of each of the others.
void turns_of_many(bool waits) {
  static constexpr light::Elsewhere at_once{
      .take = [](std::uint32_t&) { return false; },
      .sleep = [](std::uint32_t, std::uint64_t) { return false; },
      .leave = [](std::uint32_t) {},
      .rouse = [](std::uint32_t) {},
      .look =
          [](bool) {
            std::vector<task::Ticket> now;
            {
              const std::scoped_lock g(asking);
              now.swap(asked);
            }
            task::wake(now.data(), now.size());
            return !now.empty();
          },
      .left_alone = [] {},
  };
  if (light::workers() != 1) return;  // others would take from the queue
  if (waits) light::sched().elsewhere = &at_once;
  for (const std::uint32_t n : {200U, 300U, 512U, 1000U, 5000U}) {
    Turns all;
    all.last.resize(n);
    all.most = std::uint64_t{n} * 40;
    turns = &all;
    std::vector<Task> tasks;
    for (std::uint32_t i = 0; i < n; ++i)
      tasks.push_back(light::go<Again, room, std::uint32_t, bool>(stack, i, waits).val());
    all.counts = true;
    for (const Task t : tasks) join(t);
    for (const std::uint64_t t : all.last)
      if (t < all.most) all.longest = std::max(all.longest, all.most - t);
    check(all.longest <= std::uint64_t{n} * 2, "a task waits for many turns of the others");
  }
}
void turns_of_ready() { turns_of_many(false); }
void turns_of_woken() { turns_of_many(true); }

struct Order {
  const char* name;
  void (*run)();
};
const Order orders[] = {
    {"woken before parked", woken_before_parked},
    {"woken after parked", woken_after_parked},
    {"parked while woken", parked_while_woken},
    {"sent before listed", sent_before_listed},
    {"thread: sent before listed", thread_sent_before_listed},
    {"thread: woken while dozing", thread_woken_while_dozing},
    {"thread: woken before asleep", thread_woken_before_asleep},
    {"queued before the last look", queued_before_the_last_look},
    {"asleep before the look for sleepers", asleep_before_the_look_for_sleepers},
    {"thief too late", thief_too_late},
    {"message before deadline", message_before_deadline},
    {"deadline before message", deadline_before_message},
    {"select takes another", select_takes_another},
    {"ended before listed", ended_before_listed},
    {"ended before abandoned", ended_before_abandoned},
    {"ended after abandoned", ended_after_abandoned},
    {"group ended before listed", group_ended_before_listed},
    {"group ended before abandoned", group_ended_before_abandoned},
    {"group left while joined", group_left_while_joined},
    {"group ended after abandoned", group_ended_after_abandoned},
    {"group has room", group_has_room},
    {"joined twice", joined_twice},
    {"deadline added before the last look", deadline_added_before_the_last_look},
    {"deadline added while asleep", deadline_added_while_asleep},
    {"late for another task", late_for_another_task},
    {"late for another wait", late_for_another_wait},
    {"woken before it parks", woken_before_it_parks},
    {"many at once", many_at_once},
    {"gives way", gives_way},
    {"gives way at joins", gives_way_at_joins},
    {"asleep elsewhere", asleep_elsewhere},
    {"woken while it comes back", woken_while_it_comes_back},
    {"woken before it sleeps", woken_before_it_sleeps},
    {"queue of a held worker", queue_of_a_held_worker},
    {"much work wakes another", much_work_wakes_another},
    {"sent back and taken", sent_back_and_taken},
    {"turns of many that are ready", turns_of_ready},
    {"turns of many that are woken", turns_of_woken},
    {"woken while the watcher goes to rest", woken_while_the_watcher_goes_to_rest},
    {"all workers held", all_workers_held},
    {"handed on and taken", handed_on_and_taken},
    {"spare takes over", spare_takes_over},
    {"leaves a task to a sleeper", leaves_a_task_to_a_sleeper},
    {"leaves a task to the busy", leaves_a_task_to_the_busy},
    {"leaves a batch", leaves_a_batch},
    {"relieved too late", relieved_too_late},
    {"heavy: answered before a task is parked", answered_before_light_parked},
    {"heavy: answered before a thread sleeps", answered_before_thread_sleeps},
    {"heavy: answered after parked", answered_after_parked},
    {"heavy: answered at the deadline", answered_at_the_deadline},
    {"heavy: answered after the deadline", answered_after_the_deadline},
    {"heavy: waits for a thread", waits_for_a_thread},
    {"heavy: no thread in time", no_thread_in_time},
    {"heavy: free at the deadline", free_at_the_deadline},
    {"heavy: arguments go on the thread", arguments_go_on_the_thread},
    {"heavy: threads are kept", threads_are_kept},
    {"waits again as the timer comes out", waits_again_as_the_timer_comes_out},
    {"the timer comes out as it waits again", the_timer_comes_out_as_it_waits_again},
    {"a shorter wait after a long one", a_shorter_wait_after_a_long_one},
    {"wheel", wheel},
};

// ---------------------------------------------------------------- stress

// Stage passes numbers on, adding one; what is closed before it, it closes after.
struct Stage : light::Frame {
  Numbers in, out;
  std::uint32_t v = 0;
  bz::Res<std::uint32_t, bz::ChanError_> r;
  bz::Res<bz::Unit, bz::ChanError_> q;
  Stage(Frame* up, Numbers a, Numbers b) : Frame(up, &run_, nowhere), in(a), out(b) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Stage*>(f);
    for (;;) switch (h->s) {
        case 0:
          light::until(h, long_ms);
          h->r = {};
          h->s = 1;
          [[fallthrough]];
        case 1:
          if (!light::recv(h, h->in, h->r)) return false;
          if (!h->r.ok()) {
            check(h->r.err() == bz::ChanError_::Closed_, "a stage waited in vain");
            task::close(h->out);
            return true;
          }
          h->v = h->r.val() + 1;
          light::until(h, long_ms);
          h->q = {};
          h->s = 2;
          [[fallthrough]];
        case 2:
          if (!light::send(h, h->out, h->v, h->q)) return false;
          check(h->q.ok(), "a stage could not send");
          h->s = 0;
          break;
        default: return true;
      }
  }
};

// Mixer takes from two channels until it has had its share, by a select with a
// short deadline that it starts again, and starts and joins a child each time.
struct Mixer : light::Frame {
  Numbers a, b;
  std::uint32_t left;
  std::atomic<std::uint32_t>* total;
  std::uint32_t ms = 1;
  std::array<task::Node, 2> ws;
  std::optional<std::uint32_t> v;
  Task child;
  bz::Res<bz::Unit, bz::TaskError_> r;
  Mixer(Frame* up, Numbers x, Numbers y, std::uint32_t n, std::atomic<std::uint32_t>* t)
      : Frame(up, &run_, nowhere), a(x), b(y), left(n), total(t) {}
  struct Child : light::Frame {
    std::atomic<std::uint32_t>* to;
    std::uint32_t n;
    Child(Frame* up, std::atomic<std::uint32_t>* t, std::uint32_t k)
        : Frame(up, &run_, nowhere), to(t), n(k) {}
    static bool run_(Frame* f) {
      auto* h = static_cast<Child*>(f);
      *h->to += h->n;
      return true;
    }
  };
  static bool run_(Frame* f) {
    auto* h = static_cast<Mixer*>(f);
    for (;;) switch (h->s) {
        case 0:
          if (h->left == 0) return true;
          h->ws = task::nodes(task::want(h->a, task::items), task::want(h->b, task::items));
          light::until(h, h->ms++ % 4);
          h->s = 1;
          [[fallthrough]];
        case 1:
          light::settle(h->task);
          if (light::tired(h)) return false;
          h->v = h->ms % 2 != 0 ? task::take(h->a) : task::take(h->b);
          if (!h->v) h->v = h->ms % 2 != 0 ? task::take(h->b) : task::take(h->a);
          if (!h->v) {
            if (light::park(h, h->ws.data(), 2)) return false;
            h->s = 0;
            break;
          }
          task::took(*h->task);
          --h->left;
          h->child = light::go<Child, room, std::atomic<std::uint32_t>*, std::uint32_t>(
                         stack, h->total, *h->v)
                         .val();
          light::until(h, long_ms);
          h->r = {};
          h->s = 2;
          [[fallthrough]];
        case 2:
          if (!light::join(h, h->child, h->r)) return false;
          check(h->r.ok(), "a child was not joined");
          h->s = 0;
          break;
        default: return true;
      }
  }
};

void stress(std::uint64_t s, std::uint32_t scale) {
  seed = s;
  if (s % 2 == 1) light::sched().elsewhere = &elsewhere;  // some workers sleep there
  if (s % 4 < 2) light::sched().wake_after = s % 4 == 0 ? 0 : 1'000'000;
  // A long line of tasks, fed and drained by threads.
  const std::uint32_t length = 100 * scale;
  std::vector<Task> all;
  Numbers in = chan();
  const Numbers first = in;
  for (std::uint32_t i = 0; i < length; ++i) {
    const Numbers out = chan();
    auto t = light::go<Stage, room, Numbers, Numbers>(stack, in, out);
    check(t.ok(), "a task could not start");
    all.push_back(t.val());
    in = out;
  }
  // Many that take from the same two channels.
  const Numbers a = chan();
  const Numbers b = chan();
  const std::uint32_t mixers = 40 * scale;
  std::atomic<std::uint32_t> total = 0;
  for (std::uint32_t i = 0; i < mixers; ++i)
    all.push_back(
        light::go<Mixer, room, Numbers, Numbers, std::uint32_t, std::atomic<std::uint32_t>*>(
            stack, a, b, 5, &total)
            .val());
  // Many that only sleep, and time out.
  const Numbers silent = chan();
  for (std::uint32_t i = 0; i < 100 * scale; ++i)
    all.push_back(take(silent, 1 + i % 50, sum, failed));
  constexpr std::uint32_t n = 200;
  std::thread feeder([&] {
    for (std::uint32_t i = 0; i < n; ++i) send(first, i);
    task::close(first);
  });
  std::thread mixed([&] {
    for (std::uint32_t i = 0; i < mixers * 5; ++i) send(i % 3 == 0 ? a : b, 1);
  });
  std::uint32_t got = 0;
  for (std::uint32_t i = 0; i < n; ++i) {
    auto r = task::recv(in, long_ms);
    check(r.ok(), "the end of the line waited in vain");
    check(r.val() == i + length, "a number was lost or changed");
    ++got;
  }
  check(got == n && !task::recv(in, long_ms).ok(), "the end of the line is not closed");
  feeder.join();
  mixed.join();
  for (const Task t : all) join(t);
  // One group after another, of tasks of both kinds, some of them abandoned.
  std::atomic<std::uint32_t> counted = 0;
  std::uint32_t started = 0;
  for (std::uint32_t i = 0; i < 40 * scale; ++i) {
    auto g = task::group<8>();
    for (std::uint32_t k = 0; k < 12; ++k)
      started +=
          light::go_in<Counts, room, 8, std::atomic<std::uint32_t>*>(g, stack, &counted).ok();
    started += task::go(g, stack, [&counted] { ++counted; }).ok();
    check(task::join(g, i % 4 == 0 ? 0 : long_ms).ok() || i % 4 == 0, "a group was not joined");
  }
  await([&] { return counted == started; }, "a task of a group did not run");
  check(total == mixers * 5, "a message was lost or taken twice");
  check(failed == 100 * scale && sum == 0, "a deadline was lost");
  check(task::running(1000) == 0, "a task still runs");
}

}  // namespace

int main(int argc, char** argv) {
  const std::string what = argc > 1 ? argv[1] : "";
  if (what == "list") {
    for (const Order& o : orders) std::puts(o.name);
    return 0;
  }
  if (what == "forced" && argc > 2) {
    // The watcher would put right in a millisecond what a rule is to prevent.
    light::sched().watched = false;
    light::sched().wake_after = 0;
    for (const Order& o : orders)
      if (std::strcmp(o.name, argv[2]) == 0) {
        o.run();
        std::puts("ok");
        std::fflush(stdout);
        std::_Exit(0);
      }
  }
  if (what == "stress" && argc > 3) {
    stress(std::strtoull(argv[2], nullptr, 10),
           static_cast<std::uint32_t>(std::strtoul(argv[3], nullptr, 10)));
    std::puts("ok");
    std::fflush(stdout);
    std::_Exit(0);
  }
  return 2;
}
