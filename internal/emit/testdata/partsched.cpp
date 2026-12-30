// Loops and light tasks on the same workers: each order that a rule is about,
// forced, and both under random delays. `partsched forced NAME`, `partsched
// stress SEED`. parallel_test.go builds and runs it.
#define BZ_PARALLEL 1
#define BZ_POINTS 1
#define BZ_LIGHT_MAX 4096
#define BZ_CHAN_MAX 64
#include <cstring>
#include <string>

#include "blaise.hpp"

namespace {

using namespace std::chrono_literals;
using bz::i128;
namespace light = bz::light;
namespace task = bz::task;

constexpr std::size_t stack = 262144;

void check(bool ok, const char* what) {
  if (ok) return;
  std::fprintf(stderr, "FAILED: %s\n", what);
  std::fflush(stderr);
  std::_Exit(1);
}

template <class F>
void await(F done, const char* what, std::chrono::seconds most = 5s) {
  const auto end = std::chrono::steady_clock::now() + most;
  while (!done()) {
    check(std::chrono::steady_clock::now() < end, what);
    std::this_thread::sleep_for(20us);
  }
}

// Gate stops every thread that comes to a point until it is opened.
struct Gate {
  std::atomic<const char*> at = nullptr;
  std::atomic<unsigned> here = 0;
  void pass(const char* name) {
    const char* want = at.load();
    if (want == nullptr || std::strcmp(want, name) != 0) return;
    ++here;
    await([this, want] { return at.load() != want; }, "a gate was never opened");
  }
  void open() { at = nullptr; }
};
Gate gate;
std::atomic<std::uint64_t> seed = 0;

}  // namespace

void bz_point(const char* name) {
  gate.pass(name);
  const std::uint64_t s = seed.load(std::memory_order_relaxed);
  if (s == 0) return;
  static std::atomic<std::uint64_t> threads = 0;
  thread_local std::uint64_t x = s * 0x9E3779B97F4A7C15U + ++threads * 0xD1B54A32D192ED03U;
  x ^= x << 13;
  x ^= x >> 7;
  x ^= x << 17;
  if (x % 32 == 0) std::this_thread::sleep_for(std::chrono::microseconds(x >> 58));
  if (x % 32 < 4) std::this_thread::yield();
}

namespace {

const char* const nowhere[] = {"?", "?", "?"};

// Do is a light task that calls a function, after a wait of some ms if it is asked.
using Call = std::function<void()>;
struct Do : light::Frame {
  const Call* call;
  std::uint32_t ms;
  Do(Frame* up, const Call* c, std::uint32_t m) : Frame(up, &run_, nowhere), call(c), ms(m) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Do*>(f);
    if (h->s == 0) {
      h->s = 1;
      if (h->ms != 0) {
        light::aside(h, light::ticket(h), task::deadline(h->ms));
        return false;
      }
    }
    light::settle(h->task);
    (*h->call)();
    return true;
  }
};
void go(const Call& c, std::uint32_t ms = 0) {
  check(light::go<Do, BZ_LIGHT_MAX, const Call*, std::uint32_t>(stack, &c, ms).ok(),
        "a task could not start");
}

using Fault = std::uint32_t;

// each runs a loop of n parts with a first block only.
template <class F>
void each(std::uint32_t n, F part) {
  auto fault = bz::parallel<Fault, 32>(
      0, n, 1, [&](i128 i, i128, i128) { part(static_cast<std::uint32_t>(i)); }, nullptr);
  check(!fault, "a loop failed");
}

unsigned helpers() { return bz::parts::threads() - 1; }

// asleep waits until every worker sleeps. No watcher then hides what is late.
void begin(bool watched = false) {
  light::sched().watched = watched;
  light::sched().wake_after = 0;
  check(bz::parts::started(), "no worker");
  await([] { return light::all_rest(); }, "the workers do not rest");
}

// busy holds all workers but `free` in light tasks until it is opened.
struct Busy {
  std::atomic<bool> open = false;
  std::atomic<unsigned> in = 0;
  Call call = [this] {
    ++in;
    await([this] { return open.load(); }, "a held task was not let go", 20s);
    --in;
  };
  void hold(unsigned n) {
    for (unsigned i = 1; i <= n; ++i) {
      go(call);
      await([this, i] { return in == i; }, "a task did not start");
    }
  }
  void let_go() {
    open = true;
    await([this] { return in == 0; }, "a held task did not end");
  }
};

// With every worker in a part, a task from outside runs before their next parts:
// no part after the first of each goes on until it has.
void before_next_part() {
  begin();
  std::atomic<unsigned> in = 0;
  std::atomic<bool> ran = false;
  std::atomic<bool> sent = false;
  Busy busy;
  busy.hold(1);  // one worker is not asked by the loop
  const Call c = [&] { ran = true; };
  const auto lead = std::this_thread::get_id();
  each(400, [&](std::uint32_t) {
    if (std::this_thread::get_id() == lead) {
      await([&] { return in == helpers(); }, "not all came to help");
      if (!sent) {
        go(c);
        sent = true;
      }
      await([&] { return ran.load(); }, "a task waits behind more than one part");
      return;
    }
    if (!sent) {
      ++in;
      await([&] { return sent.load(); }, "the task was not sent");
      return;
    }
    await([&] { return ran.load(); }, "a task waits behind more than one part");
  });
  busy.let_go();
}

// A task that a held worker has queued is in no shared queue. Who helps is told.
void in_a_held_queue() {
  begin();
  std::atomic<unsigned> in = 0;
  std::atomic<bool> ran = false;
  std::atomic<bool> sent = false;
  std::atomic<bool> held = false;
  const Call last = [&] { ran = true; };
  const Call c = [&] {
    held = true;
    await([&] { return in == helpers(); }, "not all came to help");
    go(last);
    sent = true;
    await([&] { return ran.load(); }, "a task in the queue of a held worker waits");
  };
  go(c);
  await([&] { return held.load(); }, "a task did not start");
  const auto lead = std::this_thread::get_id();
  each(400, [&](std::uint32_t) {
    if (std::this_thread::get_id() != lead && !sent) {
      ++in;
      await([&] { return sent.load(); }, "the task was not sent");
      return;
    }
    await([&] { return ran.load(); }, "a task in the queue of a held worker waits");
  });
}

// The task is queued when a worker is about to join: too early to be told.
void queued_before_help() {
  begin();
  std::atomic<bool> ran = false;
  std::atomic<bool> held = false;
  std::atomic<bool> sent = false;
  Busy busy;
  busy.hold(light::sched().n - 2);
  const Call last = [&] { ran = true; };
  const Call c = [&] {
    held = true;
    await([&] { return gate.here != 0; }, "no one came to help");
    go(last);
    light::loops().called = false;  // as if it had been queued a moment before
    sent = true;
    gate.open();
    await([&] { return ran.load(); }, "a task queued before one helps waits");
  };
  go(c);
  await([&] { return held.load(); }, "a task did not start");
  gate.at = "help";
  each(2, [&](std::uint32_t) {
    await([&] { return ran.load(); }, "a task queued before one helps waits");
  });
  busy.let_go();
}

// A loop is offered when every worker has seen that there is none.
void offered_before_last_look() {
  gate.at = "bored";
  light::sched().watched = false;
  check(bz::parts::started(), "no worker");
  await([] { return gate.here == light::sched().n; }, "the workers are not bored");
  std::thread opens([] {
    await([] { return light::loops().wanted != 0; }, "no loop was offered");
    std::this_thread::sleep_for(20ms);
    gate.open();
  });
  std::atomic<unsigned> in = 0;
  each(2, [&](std::uint32_t) {
    ++in;
    await([&] { return in == 2; }, "no worker came to a loop");
  });
  opens.join();
}

// Every helper leaves since there is no room, and is asked for again.
void back_after_no_room() {
  begin();
  constexpr std::uint32_t far = 100;
  std::atomic<unsigned> in = 0;
  std::uint64_t sum = 0;
  auto fault = bz::parallel<Fault, 32>(
      0, 200, 1,
      [&](i128 i, i128, i128) -> std::uint32_t {
        if (i == far || i == far + 1) {
          ++in;
          await([&] { return in == 2; }, "no worker came back once there was room");
        }
        return static_cast<std::uint32_t>(i);
      },
      [&](std::uint32_t v) {
        if (v == 0)
          await([] { return light::loops().helping == 0 && light::loops().wanted == 0; },
                "a worker does not leave a loop with no room");
        sum += v;
      });
  check(!fault && sum == 19900, "a loop gave a wrong sum");
}

// A loop in a light task runs on its worker and the others, and that worker goes
// on once the parts have ended. A worker that left for a task comes back.
void in_a_light_task() {
  begin();
  std::atomic<bool> done = false;
  std::atomic<bool> ran = false;
  std::atomic<unsigned> in = 0;
  const Call other = [&] { ran = true; };
  const Call c = [&] {
    const auto lead = std::this_thread::get_id();
    each(100, [&](std::uint32_t i) {
      if (i == 0 || i == 1) {
        ++in;
        await([&] { return in >= 2; }, "no worker helps a light task");
        if (std::this_thread::get_id() != lead) go(other);
      } else if (i == 2) {
        await([&] { return ran.load(); }, "a task waits behind the loop of another");
      } else if (i == 50 || i == 51) {
        ++in;
        await([&] { return in == 4; }, "a worker that left for a task does not come back");
      }
    });
    done = true;
  };
  go(c);
  await([&] { return done.load(); }, "a loop in a light task does not end", 20s);
}

// Every worker is in a part when a deadline passes: the watcher sees it, and the
// next part waits for the task.
void deadline_behind_parts() {
  begin(true);
  std::atomic<bool> ran = false;
  const Call c = [&] { ran = true; };
  Busy busy;
  go(c, 30);
  busy.hold(1);
  const auto start = std::chrono::steady_clock::now();
  each(2000, [&](std::uint32_t) {
    if (std::chrono::steady_clock::now() - start < 40ms)
      std::this_thread::sleep_for(1ms);
    else
      await([&] { return ran.load(); }, "a deadline waits behind the parts");
  });
  busy.let_go();
}

// The loop ends while a worker is still in its last part.
void no_loop_after_its_end() {
  begin();
  for (int i = 0; i < 20; ++i) {
    std::atomic<unsigned> in = 0;
    std::atomic<unsigned> out = 0;
    const auto lead = std::this_thread::get_id();
    each(2, [&](std::uint32_t) {
      ++in;
      await([&] { return in == 2; }, "no worker helps");
      if (std::this_thread::get_id() != lead) std::this_thread::sleep_for(3ms);
      ++out;
    });
    check(out == 2, "a loop ended before its parts");
  }
}

// reserve makes a thread that waits to take over: one is relieved in a task.
void reserve() {
  begin();
  std::atomic<light::Worker*> on = nullptr;
  std::atomic<bool> leave = false;
  const Call c = [&] {
    on = light::self();
    await([&] { return leave.load(); }, "a relieved task was not let go");
  };
  Busy busy;
  busy.hold(light::workers() - 1);
  go(c);
  await([&] { return on.load() != nullptr; }, "a task did not start");
  check(light::relieve(*on), "no other thread takes over");
  leave = true;
  busy.let_go();
  await([] { return light::all_rest(); }, "no thread in reserve");
  check(light::sched().n == light::workers() + 1, "no thread in reserve");
}

// The same with a thread in reserve: it is no one that a task could wake.
void in_a_held_queue_with_a_spare() {
  reserve();
  in_a_held_queue();
}

// A worker is relieved in a part. It takes no other, and the thread that has its post
// comes to help.
void relieved_in_a_part() {
  begin();
  Busy busy;
  busy.hold(light::workers() - 1);
  std::atomic<light::Worker*> on = nullptr;
  std::atomic<bool> leave = false;
  std::atomic<bool> other = false;
  const auto lead = std::this_thread::get_id();
  each(400, [&](std::uint32_t) {
    if (std::this_thread::get_id() == lead) {
      await([&] { return on.load() != nullptr; }, "no worker helps");
      if (!leave) {
        check(light::relieve(*on), "no other thread takes over");
        std::this_thread::sleep_for(2ms);
        leave = true;
      }
      await([&] { return other.load(); }, "a post in a loop was left empty");
      std::this_thread::sleep_for(1ms);  // so that parts are left for the relieved one
      return;
    }
    // Not in its first: the wake that brought it may make it look for a task after it.
    thread_local int parts = 0;
    if (on.load() == nullptr && ++parts < 3) return;
    light::Worker* none = nullptr;
    if (on.compare_exchange_strong(none, light::self())) {
      await([&] { return leave.load(); }, "the worker was not relieved");
      return;
    }
    check(on != light::self(), "a relieved worker takes another part");
    other = true;
    std::this_thread::sleep_for(1ms);
  });
  busy.let_go();
}

// All workers are held, and a loop could use more: no thread is started for it. One
// is for a task.
void no_spare_for_a_loop() {
  begin(true);
  Busy busy;
  busy.hold(light::workers());
  each(4, [](std::uint32_t) { std::this_thread::sleep_for(15ms); });
  check(light::sched().n == light::workers(), "a thread was started for parts only");
  std::atomic<bool> ran = false;
  const Call c = [&] { ran = true; };
  go(c);
  await([&] { return ran.load(); }, "a task waits behind held workers");
  busy.let_go();
}

// Loops in main and in light tasks, among tasks that wait: every sum is right and
// all of it ends.
void stress() {
  light::sched().wake_after = seed % 2 == 0 ? 0 : 1000000;
  std::atomic<std::uint64_t> tasks = 0;
  const Call small = [&] { ++tasks; };
  const auto loop = [](std::uint32_t n) {
    std::uint64_t sum = 0;
    std::uint64_t at = 0;
    auto fault = bz::parallel<Fault, 32>(
        0, n, 1,
        [&](i128 i, i128, i128) -> std::uint64_t { return static_cast<std::uint64_t>(i) * 3; },
        [&](std::uint64_t v) {
          check(v == at * 3, "a part had its turn out of order");
          ++at;
          sum += v;
        });
    check(!fault && sum == std::uint64_t{n} * (n - 1) / 2 * 3, "a loop gave a wrong sum");
    std::atomic<std::uint64_t> all = 0;
    each(n, [&](std::uint32_t i) { all += i; });
    check(all == std::uint64_t{n} * (n - 1) / 2, "a loop left a part out");
  };
  const Call loops = [&] {
    loop(70);
    ++tasks;
  };
  std::uint64_t sent = 0;
  for (std::uint32_t round = 0; round < 60; ++round) {
    for (std::uint32_t i = 0; i < 10; ++i) go(small, i % 3);
    go(loops, round % 2);
    go(loops);
    sent += 12;
    loop(1 + (round * 7));
    if (round % 8 == 7) await([&] { return tasks == sent; }, "a task was lost");
  }
  await([&] { return tasks == sent; }, "a task was lost");
}

const struct {
  const char* name;
  void (*run)();
} orders[] = {
    {"a task before the next part", before_next_part},
    {"a task in the queue of a held worker", in_a_held_queue},
    {"a task queued before one helps", queued_before_help},
    {"offered before the last look", offered_before_last_look},
    {"back after there was no room", back_after_no_room},
    {"a loop in a light task", in_a_light_task},
    {"a deadline behind parts", deadline_behind_parts},
    {"no loop after its end", no_loop_after_its_end},
    {"in a held queue with a spare", in_a_held_queue_with_a_spare},
    {"relieved in a part", relieved_in_a_part},
    {"no spare for a loop", no_spare_for_a_loop},
};

}  // namespace

int main(int argc, char** argv) {
  check(argc == 3, "usage: partsched forced NAME | stress SEED");
  if (std::strcmp(argv[1], "stress") == 0) {
    seed = std::strtoull(argv[2], nullptr, 10);
    stress();
    std::_Exit(0);
  }
  for (const auto& o : orders)
    if (std::strcmp(o.name, argv[2]) == 0) {
      o.run();
      std::_Exit(0);
    }
  check(false, "no such order");
}
