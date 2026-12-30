// ------------------------------------------------------------------ collections

template <class T, std::size_t N>
struct List;

template <class C>
concept Elements = requires(const C& c) {
  c.data;
  c.len;
};

// The bounds of a slice are proven, so they are tested only where proofs are
// not trusted.
inline void check_part(std::size_t lo, std::size_t hi, std::size_t len) {
  if constexpr (!trust_proofs) {
    if (lo > hi || hi > len) trap("slice out of bounds");
  }
}

// Copies n elements to slots that do not overlap them. What was in the slots is
// not looked at: an element owns nothing.
template <class T>
void copy_elements(T* to, const T* from, std::size_t n) noexcept {
  if constexpr (std::is_trivially_copyable_v<T>) {
    if (n != 0) std::memcpy(to, from, n * sizeof(T));
  } else {
    for (std::size_t i = 0; i < n; i++) std::construct_at(to + i, from[i]);
  }
}

// Slice is a View[T] parameter (spec 4.3.2): where the elements of a list,
// an array, a text or a part of one are, and how many. The checker keeps it
// to the call it is made for, so what it points to is there and unchanged.
// What reads elements is written here, and the collections below ask it.
template <class T>
struct Slice {
  const T* data = nullptr;
  std::size_t len = 0;

  Slice() = default;
  Slice(const T* d, std::size_t n) : data(d), len(n) {}
  template <class C>
    requires requires(const C& c) {
      { c.data } -> std::convertible_to<const T*>;
      c.len;
    }
  explicit Slice(const C& c) : data(c.data), len(c.len) {}
  template <std::size_t N>
    requires std::is_same_v<T, std::uint8_t>
  explicit Slice(const Text<N>& t)
      // NOLINTNEXTLINE(cppcoreguidelines-pro-type-reinterpret-cast)
      : data(reinterpret_cast<const std::uint8_t*>(t.data)), len(t.len) {}
  Slice part(std::size_t lo, std::size_t hi) const {
    check_part(lo, hi, len);
    return {data + lo, hi - lo};
  }
  std::optional<T> get(i128 i) const {
    if (i < 0 || i >= static_cast<i128>(len)) return std::nullopt;
    return data[static_cast<std::size_t>(i)];
  }
  template <std::size_t C>
  List<T, C> slice(std::size_t lo, std::size_t hi) const {
    if (lo > hi || hi > len || hi - lo > C) trap("slice out of bounds");
    List<T, C> r;
    copy_elements(r.data, data + lo, hi - lo);
    r.len = hi - lo;
    return r;
  }
  template <Elements S>
  bool operator==(const S& o) const {
    if (len != o.len) return false;
    std::size_t i = 0;
    if constexpr (sizeof(T) == 1 && std::is_integral_v<T> &&
                  std::is_same_v<std::remove_cvref_t<decltype(o.data[0])>, T>) {
      // Most bytes that differ do so early, where a call costs more than
      // the test: only what follows the first eight goes to memcmp.
      constexpr std::size_t head = 8;
      if (len > head) {
        for (; i < head; i++)
          if (data[i] != o.data[i]) return false;
        const T* other = o.data;  // an array may be shorter than the head
        return std::memcmp(data + head, other + head, len - head) == 0;
      }
    }
    for (; i < len; i++)
      if (!(data[i] == o.data[i])) return false;
    return true;
  }
};

// Span is an inout View[T] parameter: as Slice, but the elements can be
// changed. Nothing changes how many there are.
template <class T>
struct Span {
  T* data = nullptr;
  std::size_t len = 0;

  Span() = default;
  Span(T* d, std::size_t n) : data(d), len(n) {}
  template <class C>
    requires requires(C& c) {
      { c.data } -> std::convertible_to<T*>;
      c.len;
    }
  explicit Span(C& c) : data(c.data), len(c.len) {}
  std::optional<T> get(i128 i) const { return Slice<T>(data, len).get(i); }
  Span part(std::size_t lo, std::size_t hi) const {
    check_part(lo, hi, len);
    return {data + lo, hi - lo};
  }
  template <std::size_t C>
  List<T, C> slice(std::size_t lo, std::size_t hi) const {
    return Slice<T>(data, len).template slice<C>(lo, hi);
  }
};

// The slots of a List. An element whose default constructor does work (an
// Id is zeroed, a record gets its fields' defaults) would have every slot
// constructed with the list: 64 KiB written for each List[CellId, max 8192]
// made, whatever it holds. When copying the element is plain memory, the
// slots sit in a union instead, which constructs none of them; push and the
// rest write a slot before it is read, as they do for any element.
template <class T, std::size_t N, bool Raw = std::is_trivially_copyable_v<T>>
struct ListSlots {
  T data[N == 0 ? 1 : N];
};
template <class T, std::size_t N>
struct ListSlots<T, N, true> {
  union {
    T data[N == 0 ? 1 : N];
  };
  constexpr ListSlots() noexcept {}  // NOLINT(modernize-use-equals-default): constructs no slot
};

template <class T, std::size_t N>
struct List : ListSlots<T, N> {
  // So a copy is as good as a move, and none is written.
  static_assert(std::is_trivially_destructible_v<T>, "an element owns nothing");

  using ListSlots<T, N>::data;  // only data[0, len) is ever read
  std::size_t len = 0;

  // Storage is left uninitialised and copies touch only the live prefix,
  // so a large, mostly empty list costs what it holds, not what it bounds.
  constexpr List() noexcept {}  // NOLINT(modernize-use-equals-default): see Text()
  List(const List& o) noexcept : len(o.len) { copy_elements(data, o.data, len); }
  List& operator=(const List& o) noexcept {
    if (this != &o) {
      copy_elements(data, o.data, o.len);
      len = o.len;
    }
    return *this;
  }
  // A literal [a, b, ...]. Each element is written once, straight into its
  // place: an initializer_list would build the elements on the stack first,
  // and copying them out reloads narrow stores with wide loads, a
  // store-forwarding stall that GCC does not optimise away (bench/inputwire).
  template <class... Us>
  static List of(Us... xs) {
    List out;
    out.set(std::move(xs)...);
    return out;
  }
  // xs = [a, b, ...] in place, with no temporary list. The elements are taken
  // by value, so xs = [xs[1], xs[0]] reads both before it writes either.
  // The checker rejects a literal longer than the bound (C010).
  template <class... Us>
  void set(Us... xs) {
    static_assert(sizeof...(Us) <= N, "list literal longer than its bound");
    std::size_t i = 0;
    ((data[i++] = T(std::move(xs))), ...);
    len = sizeof...(Us);
  }
  template <class U, std::size_t M>
  List(const List<U, M>& o) {  // NOLINT(misc-explicit-constructor): widening, as for Text
    take(o);
  }
  // The same in place, for a copy too large to be built on the stack.
  template <class U, std::size_t M>
  void take(const List<U, M>& o) {
    if (o.len > N) trap("list longer than its bound");
    for (std::size_t i = 0; i < o.len; i++) data[i] = T(o.data[i]);
    len = o.len;
  }
  // xs = [a, b, ...] from an array: a literal too long to pass as arguments.
  void assign(const T* xs, std::size_t n) {
    if (n > N) trap("list literal longer than its bound");
    copy_elements(data, xs, n);
    len = n;
  }
  Res<Unit, Full_> push(const T& x) {
    if (len == N) return Fail<Full_>{Full_::Full_};
    data[len++] = x;
    return Res<Unit, Full_>::okv(Unit{});
  }
  std::optional<T> pop() {
    if (len == 0) return std::nullopt;
    return data[--len];
  }
  std::optional<T> get(i128 i) const { return Slice<T>(data, len).get(i); }
  template <std::size_t C>
  List<T, C> slice(std::size_t lo, std::size_t hi) const {
    return Slice<T>(data, len).template slice<C>(lo, hi);
  }
  template <Elements S>
  bool operator==(const S& o) const {
    return Slice<T>(data, len) == o;
  }
};

// The growable lists of a program hold at most heap_max bytes together
// (project.toml, `heap_max`); with none set, as much as the allocator
// gives. The count is what the lists asked for, not what the allocator
// spends to give it.
#ifdef BZ_HEAP_MAX
inline constexpr std::size_t heap_max = BZ_HEAP_MAX;
#else
inline constexpr std::size_t heap_max = SIZE_MAX;
#endif
inline std::atomic<std::size_t> heap_used{
    0};  // NOLINT(cppcoreguidelines-avoid-non-const-global-variables)
inline bool heap_take(std::size_t n) noexcept {
  if (heap_max == SIZE_MAX) return true;
  std::size_t used = heap_used.load(std::memory_order_relaxed);
  do {
    if (n > heap_max - used) return false;
  } while (!heap_used.compare_exchange_weak(used, used + n, std::memory_order_relaxed));
  return true;
}
inline void heap_give(std::size_t n) noexcept {
  if (heap_max != SIZE_MAX) heap_used.fetch_sub(n, std::memory_order_relaxed);
}

// Vec is a growable list (spec 4.3.1): `List[T]` and `Bytes` written with no
// max. Its elements are on the heap and it has one owner: it moves, and is
// never copied, so nothing else can see the storage it gives back when it
// grows or goes out of scope. Adding to it asks the allocator for memory,
// and answers NoMemory when there is none, or when the list would pass
// `max` elements: the bound that lets a length fit an integer.
template <class T>
struct Vec {
  static_assert(std::is_trivially_destructible_v<T>, "an element owns nothing");
  static_assert(alignof(T) <= alignof(std::max_align_t), "malloc aligns the elements");
  static constexpr std::size_t max = 2147483647;

  std::size_t len = 0;
  T* data = nullptr;  // only data[0, len) is ever read
  std::size_t cap = 0;

  Vec() noexcept = default;
  Vec(const Vec&) = delete;
  Vec& operator=(const Vec&) = delete;
  Vec(Vec&& o) noexcept
      : len(std::exchange(o.len, 0)),
        data(std::exchange(o.data, nullptr)),
        cap(std::exchange(o.cap, 0)) {}
  Vec& operator=(Vec&& o) noexcept {
    if (this != &o) {
      release();
      len = std::exchange(o.len, 0);
      data = std::exchange(o.data, nullptr);
      cap = std::exchange(o.cap, 0);
    }
    return *this;
  }
  ~Vec() { release(); }
  void release() noexcept {
    heap_give(cap * sizeof(T));
    heap_free(data);
  }

  // xs = []: emptied, the list keeps its storage for what comes next.
  void set() { len = 0; }

  // reserve makes room for n more elements. False, and nothing changed,
  // when the allocator has no memory for them, the program's lists would
  // pass heap_max, or this one would pass max.
  [[nodiscard]] bool reserve(std::size_t n) {
    if (n <= cap - len) return true;
    if (n > max - len) return false;
    const std::size_t want = len + n;
    std::size_t grown = std::min(std::max(cap < 8 ? 8 : cap * 2, want), max);
    if (grown > SIZE_MAX / sizeof(T)) return false;
    // Twice as much is a guess at what comes next: when that much is
    // not to be had, what was asked for may still be.
    if (!heap_take((grown - cap) * sizeof(T))) {
      grown = want;
      if (!heap_take((grown - cap) * sizeof(T))) return false;
    }
    constexpr bool plain = std::is_trivially_copyable_v<T>;
    T* const p = static_cast<T*>(heap_resize(plain ? data : nullptr, grown * sizeof(T)));
    if (p == nullptr) {
      heap_give((grown - cap) * sizeof(T));
      return false;
    }
    if constexpr (!plain) {
      copy_elements(p, data, len);
      heap_free(data);
    }
    data = p;
    cap = grown;
    return true;
  }

  // x is taken by value: it may be an element of this list, which growing
  // moves.
  Res<Unit, NoMemory_> push(T x) {
    if (!reserve(1)) return Fail<NoMemory_>{NoMemory_::NoMemory_};
    std::construct_at(data + len, std::move(x));
    len++;
    return Res<Unit, NoMemory_>::okv(Unit{});
  }
  std::optional<T> pop() {
    if (len == 0) return std::nullopt;
    return data[--len];
  }
  std::optional<T> get(i128 i) const { return Slice<T>(data, len).get(i); }
  template <std::size_t C>
  List<T, C> slice(std::size_t lo, std::size_t hi) const {
    return Slice<T>(data, len).template slice<C>(lo, hi);
  }
  template <Elements S>
  bool operator==(const S& o) const {
    return Slice<T>(data, len) == o;
  }
};

// How many bytes of storage lie behind s.data: what a copy may read past
// the elements it wants (the wild copy of append).
template <class S>
constexpr std::size_t storage_bytes(const S& s) {
  return sizeof(s.data);
}
template <class T>
constexpr std::size_t storage_bytes(const Vec<T>& s) {
  return s.cap * sizeof(T);
}
template <class T>
constexpr std::size_t storage_bytes(const Slice<T>& s) {
  return s.len * sizeof(T);
}
template <class T>
constexpr std::size_t storage_bytes(const Span<T>& s) {
  return s.len * sizeof(T);
}

// Queue is a bounded FIFO over a ring: push and pop are O(1) and never
// move the elements that stay. Only the live slots are ever read; copies
// touch only those, as List's do. A Stack is a List: push and pop work at
// its end.
template <class T, std::size_t N>
struct Queue {
  std::size_t head = 0;  // slot of the front element
  std::size_t len = 0;
  T data[N == 0 ? 1 : N];

  constexpr Queue() noexcept {}  // NOLINT(modernize-use-equals-default): see Text()
  Queue(const Queue& o) noexcept : len(o.len) {
    for (std::size_t i = 0; i < len; i++) data[i] = o.at(i);
  }
  Queue& operator=(const Queue& o) noexcept {
    if (this != &o) {
      for (std::size_t i = 0; i < o.len; i++) data[i] = o.at(i);
      head = 0;
      len = o.len;
    }
    return *this;
  }
  template <class U, std::size_t M>
  Queue(const Queue<U, M>& o) {  // NOLINT(misc-explicit-constructor): widening, as for List
    if (o.len > N) trap("queue longer than its bound");
    for (std::size_t i = 0; i < o.len; i++) data[i] = T(o.at(i));
    len = o.len;
  }
  // A literal [front, ..., back], written in place as List::of is.
  template <class... Us>
  static Queue of(Us... xs) {
    Queue out;
    out.set(std::move(xs)...);
    return out;
  }
  template <class... Us>
  void set(Us... xs) {
    static_assert(sizeof...(Us) <= N, "queue literal longer than its bound");
    std::size_t i = 0;
    ((data[i++] = T(std::move(xs))), ...);
    head = 0;
    len = sizeof...(Us);
  }
  // at is the i-th element from the front; i < len.
  T& at(std::size_t i) { return data[slot(i)]; }
  const T& at(std::size_t i) const { return data[slot(i)]; }
  Res<Unit, Full_> push(const T& x) {
    if (len == N) return Fail<Full_>{Full_::Full_};
    data[slot(len++)] = x;
    return Res<Unit, Full_>::okv(Unit{});
  }
  std::optional<T> pop() {
    if (len == 0) return std::nullopt;
    std::optional<T> r(data[head]);
    head = head + 1 == N ? 0 : head + 1;
    len--;
    return r;
  }

 private:
  // head + i < 2N, so one subtraction wraps it: no division.
  [[nodiscard]] std::size_t slot(std::size_t i) const {
    const std::size_t k = head + i;
    return k >= N ? k - N : k;
  }
};

template <class T, std::size_t N>
struct Array {
  static constexpr std::size_t len = N;
  T data[N == 0 ? 1 : N] = {};

  // filled(v) in Blaise.
  static Array filled(const T& v) {
    Array out;
    out.fill(v);
    return out;
  }
  // filled(v) written over an array in place, as a state is reset: the
  // array is never built as a temporary on the stack.
  void fill(const T& v) {
    for (std::size_t i = 0; i < N; i++) data[i] = v;
  }
  // As List::of: each element written once, straight into its place.
  template <class... Us>
  static Array of(Us... xs) {
    static_assert(sizeof...(Us) == N, "array literal of the wrong length");
    Array a;
    std::size_t i = 0;
    ((a.data[i++] = T(std::move(xs))), ...);
    return a;
  }
  std::optional<T> get(i128 i) const { return Slice<T>(data, len).get(i); }
  template <std::size_t C>
  List<T, C> slice(std::size_t lo, std::size_t hi) const {
    return Slice<T>(data, len).template slice<C>(lo, hi);
  }
  template <Elements S>
  bool operator==(const S& o) const {
    return Slice<T>(data, len) == o;
  }
};

// utf8(b) in Blaise: the bytes of a list, array or slice as text, or none
// when they are not well-formed UTF-8.
template <std::size_t N, class B>
std::optional<Text<N>> utf8(const B& b) {
  const std::string_view s(reinterpret_cast<const char*>(b.data), b.len);
  if (s.size() > N || !valid_utf8(s)) return std::nullopt;
  return Text<N>(s);
}

// ------------------------------------------------------------------ integers

// v is an i128, or a std::int64_t where that holds v, lo and hi.
template <class S, class V>
inline std::optional<S> narrow(V v, i128 lo, i128 hi) {
  if (v < static_cast<V>(lo) || v > static_cast<V>(hi)) return std::nullopt;
  return static_cast<S>(v);
}

// to_int(x) in Blaise: x cut towards zero, or nothing when it is a NaN or
// falls outside lo..=hi. The conversion is what cuts it. A float this side of
// 2^126 converts exactly but for its fraction, so the range is tested on the
// integer.
template <class S, class F>
inline std::optional<S> to_int(F x, i128 lo, i128 hi) {
  // Most values fit 64 bits: converted there, without the library call
  // (__fixdfti) a conversion to 128 bits costs. A NaN fails this test too.
  if (x >= static_cast<F>(-0x1p63) && x < static_cast<F>(0x1p63)) {
    const auto v = static_cast<std::int64_t>(x);
    if (v < lo || v > hi) return std::nullopt;
    return static_cast<S>(v);
  }
  // What does not fit 64 bits is outside a range that does.
  if (lo >= INT64_MIN && hi <= INT64_MAX) return std::nullopt;
  // A NaN fails both comparisons, which the form De Morgan gives would not.
  // NOLINTNEXTLINE(readability-simplify-boolean-expr)
  if (!(x > static_cast<F>(-0x1p126) && x < static_cast<F>(0x1p126))) return std::nullopt;
  const i128 v = static_cast<i128>(x);
  if (v < lo || v > hi) return std::nullopt;
  return static_cast<S>(v);
}

#ifndef BZ_FREESTANDING
// to_f32(x) in Blaise for an F64: the nearest F32, or nothing when x is
// finite and past the largest F32, which would round to an infinity. An
// infinity or a NaN stays what it is. The test comes first: converting a
// double out of float's range is undefined in C++.
inline std::optional<float> to_f32(double x) {
  if (std::isfinite(x) && std::fabs(x) >= 0x1.ffffffp127) return std::nullopt;
  return static_cast<float>(x);
}
#endif

enum class Op : std::uint8_t { Add, Sub, Mul, Div };

// mul_exact is a * b when it fits. It is written out: the builtin for 128
// bits calls __muloti4, which libgcc does not have, so that a program built
// by clang against libgcc (Linux on arm64) would not link.
inline bool mul_exact(i128 a, i128 b, i128& r) {
  if (a == static_cast<std::int64_t>(a) && b == static_cast<std::int64_t>(b)) {
    // Under 2^126 in size. Multiplied unsigned: the sanitizer tests a signed
    // product by calling the very routine this function is here to avoid.
    r = static_cast<i128>(static_cast<u128>(a) * static_cast<u128>(b));
    return true;
  }
  const bool neg = (a < 0) != (b < 0);
  const u128 ua = a < 0 ? u128{0} - static_cast<u128>(a) : static_cast<u128>(a);
  const u128 ub = b < 0 ? u128{0} - static_cast<u128>(b) : static_cast<u128>(b);
  const u128 top = (u128{1} << 127U) - (neg ? 0U : 1U);
  // By halves, as a division of 128 bits is a call to a library, which a
  // kernel does not have. Both high halves would be past 2^128.
  const u128 low = ~std::uint64_t{0};
  if ((ua >> 64U) != 0 && (ub >> 64U) != 0) return false;
  const u128 cross = ((ua >> 64U) * (ub & low)) + ((ub >> 64U) * (ua & low));
  if ((cross >> 63U) > 1) return false;
  const u128 p = (cross << 64U) + ((ua & low) * (ub & low));
  if (p < (cross << 64U) || p > top) return false;
  r = static_cast<i128>(neg ? u128{0} - p : p);
  return true;
}

}  // namespace bz
