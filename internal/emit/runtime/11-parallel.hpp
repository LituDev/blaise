// ------------------------------------------------------------------ parallel for

template <class T>
inline constexpr bool is_res = false;
template <class T, class E>
inline constexpr bool is_res<Res<T, E>> = true;

// parallel_then has the turn of one part: `given` is what its work gave.
template <class Fault, class Given, class Then>
void parallel_then(Given& given, Then& then, std::optional<Fault>& fault) {
  if (fault) return;
  if constexpr (is_res<Given>) {
    if (!given.ok()) {
      fault.emplace(given.err());
      return;
    }
    if constexpr (std::is_invocable_v<Then&, decltype(given.val())>) {
      parallel_then<Fault>(given.val(), then, fault);
    }
  } else {
    using After = decltype(then(given));
    if constexpr (std::is_void_v<After>) {
      then(given);
    } else if constexpr (std::is_same_v<After, bool>) {
      if (!then(given)) fault.emplace();
    } else {
      auto after = then(given);
      if (!after.ok()) fault.emplace(after.err());
    }
  }
}

#ifdef BZ_PARALLEL
namespace parts {

using Did = light::Parts::Did;

// Order gives out the parts of one loop. No part is given out before there is
// room for what it gives: `most` parts at a time lie between those that had
// their turn and those not started.
struct Order {
  std::mutex m;  // for the thread of the loop, where it sleeps, and for its failure
  const std::uint64_t count, most;
  std::atomic<std::uint64_t> next{0};  // the part to give out
  std::atomic<std::uint64_t> had{0};   // how many had their turn
  std::atomic<unsigned> gone{0};       // how many workers left for want of room

  Order(std::uint64_t n, std::uint64_t k) noexcept : count(n), most(k) {}

  // take gives the next part.
  Did take(std::uint64_t& n) {
    for (;;) {
      const std::uint64_t h = had;  // first, so that it is not past next
      n = next;
      if (n >= count) return Did::None;
      if (n - h >= most) return Did::Full;
      if (next.compare_exchange_weak(n, n + 1)) return Did::One;
    }
  }

  // back is how many workers to ask for again: those who left for want of room,
  // once half of it is free. Only the thread of the loop asks.
  unsigned back() {
    if (gone == 0 || next - had > most / 2) return 0;
    const unsigned n = gone.exchange(0);
    return next < count ? n : 0;
  }
};

// Turns keeps what the parts gave until the second block has had it. One thread,
// that of the loop, takes the turns; any may put. Ahead is how many parts may be
// worked on or wait for their turn at a time (check.partsAhead).
template <class Given, std::uint64_t Ahead>
class Turns {
  struct Slot {
    union {
      Given v;
    };
    std::atomic<bool> full{false};
    Slot() noexcept {}  // NOLINT(modernize-use-equals-default): nothing given yet
    ~Slot() {}          // NOLINT(modernize-use-equals-default): emptied by its turn
    Slot(const Slot&) = delete;
    Slot& operator=(const Slot&) = delete;
  };
  Order& o_;
  std::condition_variable ready_;
  std::atomic<bool> asleep_{false};
  std::array<Slot, Ahead> slots_;

 public:
  explicit Turns(Order& o) noexcept : o_(o) {}

  template <class Make>
  void put(std::uint64_t n, Make make) {
    Slot& s = slots_[n % Ahead];
    ::new (static_cast<void*>(std::addressof(s.v))) Given(make());
    s.full.store(true);
    if (!asleep_ || n != o_.had) return;
    const std::scoped_lock g(o_.m);
    ready_.notify_one();
  }

  // now is what the part whose turn it is gave, or null when it has not ended
  // and the caller does not wait. There is one whose turn it is.
  Given* now(bool wait) {
    Slot& s = slots_[o_.had % Ahead];
    if (wait && !s.full) {
      std::unique_lock<std::mutex> g(o_.m);
      asleep_ = true;
      ready_.wait(g, [&s] { return s.full.load(); });
      asleep_ = false;
    }
    return s.full ? std::addressof(s.v) : nullptr;
  }

  // done ends the turn. It gives false when it was the last.
  bool done() {
    const std::uint64_t h = o_.had;
    Slot& s = slots_[h % Ahead];
    std::destroy_at(std::addressof(s.v));
    s.full = false;
    o_.had = h + 1;
    return h + 1 < o_.count;
  }
};

// in_part says that this thread works on a part: a loop in it stays on it.
inline thread_local bool in_part = false;

// threads is how many work on a loop, with the one that has it: as many as there
// are workers.
inline unsigned threads() {
  static const unsigned n = light::workers();
  return n;
}

// started starts the n workers that help with a loop, if they are not there. With
// none, for want of memory, the thread of the loop does all of it.
inline bool started(unsigned n = threads()) {
#ifdef BZ_STACK_MAX
  return light::start(BZ_STACK_MAX, n);
#else
  return light::start(std::size_t{8} << 20U, n);
#endif
}

#ifdef BZ_PART_DELAY
// delay holds the part n of count back, for a time that these two and
// BLAISE_PART_DELAY decide: a test then sees parts end in orders that are rare.
inline void delay(std::uint64_t n, std::uint64_t count) {
  static const char* const seed = std::getenv("BLAISE_PART_DELAY");
  if (seed == nullptr) return;
  std::uint64_t x = std::strtoull(seed, nullptr, 10);
  for (const std::uint64_t y : {count, n, std::uint64_t{1}}) {
    x = (x + y + 1) * 0x9E3779B97F4A7C15U;
    x = (x ^ (x >> 29U)) * 0xBF58476D1CE4E5B9U;
  }
  std::this_thread::sleep_for(
      std::chrono::microseconds((x >> 40U) % 4 == 0 ? (x >> 48U) % 900 : 0));
}
#endif

// Loop is one parallel for. work(n) works on the part numbered n.
template <class Fault, std::uint64_t Ahead, class Given, class Part, class Then>
class Loop final : light::Parts {
  static constexpr bool second =
      !std::is_same_v<Given, void> && !std::is_same_v<Then, std::nullptr_t>;
  struct Nothing {
    explicit Nothing(Order& /*unused*/) noexcept {}
  };
  using Kept = std::conditional_t<second, Given, int>;
  Order order_;
  std::conditional_t<second, Turns<Kept, Ahead>, Nothing> turns_;
  Part& part_;
  Then& then_;
  std::optional<Fault> fault_;
  std::uint64_t failed_ = 0;  // the part of fault_; both with the lock of the order

  // on runs the first block of the part n, on whatever thread this is.
  void on(std::uint64_t n) {
#ifdef BZ_PART_DELAY
    delay(n, order_.count);
#endif
    if constexpr (second) {
      turns_.put(n, [&] { return part_(n); });
    } else if constexpr (is_res<Given>) {
      auto given = part_(n);
      if (given.ok()) return;
      const std::scoped_lock g(order_.m);
      if (fault_ && failed_ < n) return;
      fault_.emplace(given.err());
      failed_ = n;
    } else {
      part_(n);
    }
  }

  // part works on the next part, if there is one to be had.
  Did part() {
    std::uint64_t n = 0;
    const Did did = order_.take(n);
    if (did != Did::One) return did;
    in_part = true;
    on(n);
    in_part = false;
    return did;
  }

  Did one() override {
    const Did did = part();
    if (did == Did::Full) ++order_.gone;
    return did;
  }

  // lead is what the thread of the loop does: a turn when there is one, else a
  // part, else it waits for the turn that comes.
  void lead() {
    if constexpr (second) {
      for (bool more = true; more;) {
        Given* given = turns_.now(false);
        if (given == nullptr) {
          if (part() == Did::One) continue;
          given = turns_.now(true);
        }
        parallel_then<Fault>(*given, then_, fault_);
        more = turns_.done();
        if (const unsigned n = order_.back(); n != 0) light::ask(*this, n);
      }
    } else {
      while (part() == Did::One) {
      }
    }
  }

 public:
  Loop(std::uint64_t count, Part& part, Then& then) noexcept
      : order_(count, second ? Ahead : count), turns_(order_), part_(part), then_(then) {}

  std::optional<Fault> run() {
    const std::uint64_t most = std::min(order_.count, order_.most);
    const unsigned help = static_cast<unsigned>(std::min<std::uint64_t>(most, threads())) - 1;
    light::offer(*this, help);  // first, so that a new worker finds it
    started(help);
    lead();
    light::withdraw(*this);
    return std::move(fault_);
  }
};

}  // namespace parts
#endif

// parallel runs the parts of from..to, `size` long but for the last (spec 9.1).
// work(number, at, end) is the first block, and gives what the part gives; then
// is the second, run for one part at a time, in their order, on the thread of
// the loop, or null when there is none. A block that can fail gives a Res, and in
// a test the second gives false when the test fails.
//
// Every part's work is done, whatever fails. The first failure in the order of
// the parts is the one given, and `then` is not run for a later part.
//
// At most Ahead values wait for `then`.
//
// This is the one place that knows on which threads the parts run.
template <class Fault, std::uint64_t Ahead, class Work, class Then>
std::optional<Fault> parallel(i128 from, i128 to, i128 size, Work work, Then then) {
  std::optional<Fault> fault;
  using Given = decltype(work(from, from, to));
#ifdef BZ_PARALLEL
  // As many as 2^64 parts would not end: their number fits.
  const i128 count = to <= from ? 0 : ((to - from - 1) / size) + 1;
  if (count > 1 && !parts::in_part && parts::threads() > 1) {
    auto part = [&](std::uint64_t n) -> Given {
      const i128 at = from + (static_cast<i128>(n) * size);
      return work(static_cast<i128>(n), at, size < to - at ? at + size : to);
    };
    return parts::Loop<Fault, Ahead, Given, decltype(part), Then>(static_cast<std::uint64_t>(count),
                                                                  part, then)
        .run();
  }
#endif
  i128 number = 0;
  for (i128 at = from; at < to; ++number) {
    const i128 end = size < to - at ? at + size : to;
    if constexpr (std::is_void_v<Given>) {
      work(number, at, end);
    } else {
      auto given = work(number, at, end);
      parallel_then<Fault>(given, then, fault);
    }
    at = end;
  }
  return fault;
}

