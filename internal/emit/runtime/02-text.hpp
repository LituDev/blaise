// ------------------------------------------------------------------ text

template <std::size_t N>
struct Text {
  std::size_t len = 0;
  char data[N == 0 ? 1 : N];  // only data[0, len) is ever read

  // Not "= default": value-initialising would zero the whole buffer.
  constexpr Text() noexcept {}  // NOLINT(modernize-use-equals-default)
  // Zeroed, for a static that must be constant-initialised (Site): the
  // constructor above leaves data indeterminate, which a constant cannot be.
  struct Zeroed {};
  constexpr explicit Text(Zeroed /*unused*/) noexcept : data{} {}
  Text(const Text& o) noexcept : len(o.len) {
    if (len != 0) std::memcpy(data, o.data, len);
  }
  Text& operator=(const Text& o) noexcept {
    if (this != &o) {
      len = o.len;
      if (len != 0) std::memcpy(data, o.data, len);
    }
    return *this;
  }
  explicit Text(std::string_view s) { set(s); }
  // Widening, or narrowing proven by the checker; generated code converts implicitly.
  template <std::size_t M>
  Text(const Text<M>& o) {  // NOLINT(misc-explicit-constructor)
    set(o.view());
  }
  // The same in place, for a copy too large to be built on the stack.
  template <std::size_t M>
  void take(const Text<M>& o) {
    set(o.view());
  }
  void set(std::string_view s) {
    if (s.size() > N) trap("text longer than its bound");
    len = s.size();
    if (len != 0) std::memcpy(data, s.data(), len);
  }
  std::string_view view() const { return std::string_view(data, len); }
  template <std::size_t C>
  Text<C> slice(std::size_t lo, std::size_t hi) const {
    if (lo > hi || hi > len) trap("text slice out of bounds");
    return Text<C>(std::string_view(data + lo, hi - lo));
  }
  // append copies as much of s as fits.
  void append(std::string_view s) {
    const std::size_t n = std::min(s.size(), N - len);
    if (n != 0) std::memcpy(data + len, s.data(), n);
    len += n;
  }
  template <std::size_t M>
  bool operator==(const Text<M>& o) const {
    return view() == o.view();
  }
  template <std::size_t M>
  auto operator<=>(const Text<M>& o) const {
    return view() <=> o.view();
  }
};

// ------------------------------------------------------------------ errors

enum class Exit_ : std::uint8_t { Success_, Failure_ };
enum class EnvError_ : std::uint8_t { Absent_, Invalid_ };
enum class Stale_ : std::uint8_t { Stale_ };
enum class Full_ : std::uint8_t { Full_ };
enum class OutOfRange_ : std::uint8_t { OutOfRange_ };
enum class NoMemory_ : std::uint8_t { NoMemory_ };
enum class NetError_ : std::uint8_t {
  Wait_,
  Closed_,
  Full_,
  Stale_,
  Denied_,
  InUse_,
  Invalid_,
  Failed_,
};

enum class ChanError_ : std::uint8_t { Timeout_, Closed_ };
enum class TaskError_ : std::uint8_t { Timeout_, Full_ };

inline std::string_view name_of(ChanError_ e) {
  return e == ChanError_::Timeout_ ? "Timeout" : "Closed";
}
inline std::string_view name_of(TaskError_ e) {
  return e == TaskError_::Timeout_ ? "Timeout" : "Full";
}
inline std::string_view name_of(Exit_ e) { return e == Exit_::Success_ ? "Success" : "Failure"; }
inline std::string_view name_of(EnvError_ e) {
  return e == EnvError_::Absent_ ? "Absent" : "Invalid";
}
inline std::string_view name_of(Stale_ /*e*/) { return "Stale"; }
inline std::string_view name_of(Full_ /*e*/) { return "Full"; }
inline std::string_view name_of(OutOfRange_ /*e*/) { return "OutOfRange"; }
inline std::string_view name_of(NoMemory_ /*e*/) { return "NoMemory"; }

inline std::string_view name_of(NetError_ e) {
  switch (e) {
    case NetError_::Wait_: return "Wait";
    case NetError_::Closed_: return "Closed";
    case NetError_::Full_: return "Full";
    case NetError_::Stale_: return "Stale";
    case NetError_::Denied_: return "Denied";
    case NetError_::InUse_: return "InUse";
    case NetError_::Invalid_: return "Invalid";
    case NetError_::Failed_: break;
  }
  return "Failed";
}

// valid_utf8 reports whether s is well-formed UTF-8: no stray continuation
// byte, no overlong form, no surrogate, nothing above U+10FFFF. Text holds
// only such bytes (spec 4), so text read from outside is checked with it.
inline bool valid_utf8(std::string_view s) noexcept {
  const auto* p = reinterpret_cast<const unsigned char*>(s.data());
  const std::size_t n = s.size();
  std::size_t i = 0;
  while (i < n) {
    const unsigned c = p[i];
    if (c < 0x80) {  // ASCII, the common case
      ++i;
      continue;
    }
    std::size_t len = 0;
    unsigned lo = 0x80;
    unsigned hi = 0xBF;  // the range of the second byte
    if (c >= 0xC2 && c <= 0xDF) {
      len = 2;
    } else if (c >= 0xE0 && c <= 0xEF) {
      len = 3;
      if (c == 0xE0) lo = 0xA0;  // overlong
      if (c == 0xED) hi = 0x9F;  // surrogates
    } else if (c >= 0xF0 && c <= 0xF4) {
      len = 4;
      if (c == 0xF0) lo = 0x90;  // overlong
      if (c == 0xF4) hi = 0x8F;  // above U+10FFFF
    } else {
      return false;
    }
    if (n - i < len) return false;
    if (p[i + 1] < lo || p[i + 1] > hi) return false;
    for (std::size_t k = 2; k < len; ++k)
      if (p[i + k] < 0x80 || p[i + k] > 0xBF) return false;
    i += len;
  }
  return true;
}
template <class E>
inline Text<128> describe(E e) {
  return Text<128>(name_of(e));
}

// Fail<E> converts to any Res<T, E>.
template <class E>
struct Fail {
  E e;
};
template <class E>
Fail(E) -> Fail<E>;

// g++ makes a small record in memory, field by field, and then loads it into two
// registers at once to return it, for which the processor waits until all fields
// are written: next of std.encoding.json was 2.4 times slower for it. A type whose
// destructor is written out is returned through memory, where each field is read as
// it was written. clang makes it in the registers.
#if defined(__GNUC__) && !defined(__clang__)
struct InMemory {
  constexpr InMemory() = default;
  constexpr InMemory(const InMemory&) = default;
  constexpr InMemory(InMemory&&) = default;
  constexpr InMemory& operator=(const InMemory&) = default;
  constexpr InMemory& operator=(InMemory&&) = default;
  constexpr ~InMemory() {}  // NOLINT(modernize-use-equals-default): that is the point
};
struct InRegisters {};
template <class T>
using Returned = std::conditional_t<std::is_class_v<T> && (sizeof(T) > 4), InMemory, InRegisters>;
#else
template <class T>
struct Returned {};
#endif

// nothing is what a local std::optional is made of. GCC works out before the program
// runs what the constructor of a local variable gives, where it can, and then writes
// all of the variable, the room for the value too. This it cannot work out.
inline std::nullopt_t nothing() noexcept { return std::nullopt; }

// Res is the value of a fallible call: a T, or an error E.
template <class T, class E>
struct Res : Returned<T> {
  // The value comes first and the flag last, as in std::optional: with the
  // flag first, clang builds a returned Res in memory and reloads it with
  // wider loads than the stores (a store-forwarding stall), which made the
  // ported input_wire decoders 1.6 times slower (bench/inputwire).
  // A Unit has no byte of its own: with one the Res is of three, which g++ writes one
  // at a time and loads two at once to return it (docs/slow.md).
  [[no_unique_address]] T v{};
  E e{};
  bool ok_ = false;

  // Written out, or Res{} would clear all of v first, however large.
  // Nor is it constexpr: see nothing.
  Res() noexcept {}           // NOLINT(modernize-use-equals-default)
  Res(Fail<E> f) : e(f.e) {}  // NOLINT(misc-explicit-constructor): `return Fail{...}` converts
  static Res okv(T x) {
    Res r;
    r.ok_ = true;
    r.v = std::move(x);
    return r;
  }
  bool ok() const { return ok_; }
  T& val() { return v; }
  E& err() { return e; }
};

// or_fail gives a std::optional from the runtime the type Blaise sees: a
// conversion or checked operation is T or OutOfRange, an insert Id or Full.
template <class E, class T>
Res<T, E> or_fail(std::optional<T> o, E e) {
  if (o) return Res<T, E>::okv(std::move(*o));
  return Fail<E>{e};
}

// t.append(s) in Blaise: all of s, or nothing and Full. Copying a prefix
// could cut a UTF-8 sequence in two, so a partial append is never made.
template <std::size_t N, std::size_t M>
Res<Unit, Full_> append(Text<N>& t, const Text<M>& s) {
  if (s.len > N - t.len) return Fail<Full_>{Full_::Full_};
  if (s.len != 0) std::memmove(t.data + t.len, s.data, s.len);  // s may be t itself
  t.len += s.len;
  return Res<Unit, Full_>::okv(Unit{});
}

// ------------------------------------------------------------------ foreign handles

// Owned is a foreign handle with one owner (spec 14). R releases it; a moved
// from or default Owned holds H{} and releases nothing.
template <class H, class R>
class Owned {
  H h_{};

 public:
  Owned() noexcept = default;
  explicit Owned(H h) noexcept : h_(h) {}
  Owned(const Owned&) = delete;
  Owned& operator=(const Owned&) = delete;
  Owned(Owned&& o) noexcept : h_(o.release()) {}
  Owned& operator=(Owned&& o) noexcept {
    if (this != &o) {
      reset();
      h_ = o.release();
    }
    return *this;
  }
  ~Owned() { reset(); }
  void reset() noexcept {
    if (h_ != H{}) R{}(release());
  }
  H get() const noexcept { return h_; }
  H release() noexcept { return std::exchange(h_, H{}); }
};

// CStr is a text passed to C NUL-terminated ($t.cstr, spec 14). set fails
// when the text holds a zero byte, which C would read as its end.
template <std::size_t N>
struct CStr {
  char data[N + 1];
  bool set(std::string_view s) noexcept {
    if (s.size() > N || std::memchr(s.data(), 0, s.size()) != nullptr) return false;
    if (!s.empty()) std::memcpy(data, s.data(), s.size());
    data[s.size()] = 0;
    return true;
  }
};

// from_cstr copies the C string a foreign function returned into a text:
// longer than N bytes, or not UTF-8, means the contract is wrong.
template <std::size_t N>
Text<N> from_cstr(const char* s, const char* what) {
  std::size_t n = 0;
  while (n <= N && s[n] != 0) ++n;  // never reads past byte N
  if (n > N || !valid_utf8(std::string_view(s, n))) trap(what);
  return Text<N>(std::string_view(s, n));
}

// to_c converts a field of a record to the type of the C struct member it
// mirrors (spec 14). An integer must fit the member, or the contract is wrong.
template <class C, class V>
C to_c(V v, const char* what) {
  if constexpr (std::is_integral_v<C> && std::is_integral_v<V> && !std::is_same_v<V, bool>) {
    if (I(v) < I(std::numeric_limits<C>::min()) || I(v) > I(std::numeric_limits<C>::max()))
      trap(what);
  }
  return static_cast<C>(v);
}

// from_c writes a C value, such as a vector register, to an array as the
// bits it is: what a foreign function that returns an array gives.
template <class A, class C>
void from_c(A& a, const C& x) {
  static_assert(sizeof(A) == sizeof(C), "the C value has not the size of the array");
  static_assert(std::is_trivially_copyable_v<A> && std::is_trivially_copyable_v<C>);
  std::memcpy(a.data, &x, sizeof(A));
}

// array_to_c is the way back: the member of a C struct may be an array of its own.
template <class C, class A>
void array_to_c(C& x, const A& a) {
  static_assert(sizeof(A) == sizeof(C), "the C value has not the size of the array");
  static_assert(std::is_trivially_copyable_v<A> && std::is_trivially_copyable_v<C>);
  std::memcpy(&x, a.data, sizeof(A));
}

// same_kind: a V in memory is a C, both numbers of one size, or both not.
template <class V, class C>
inline constexpr bool same_kind =
    sizeof(V) == sizeof(C) && std::is_floating_point_v<V> == std::is_floating_point_v<C>;

// as_c is a list of records where it is, as the C structs that they mirror; that
// they lie in memory alike is asserted beside it.
template <class C, class V>
const C* as_c(const V* p) noexcept {
  return reinterpret_cast<const C*>(p);
}

// OutSlot is the slot a foreign function writes a `set` integer or Bool to
// (spec 14). It converts to a pointer to whichever integer type the C
// function expects; value() reads what was written, widened to i128, and the
// generated code checks the declared range before storing it.
class OutSlot {
  alignas(8) unsigned char buf_[8]{};
  i128 (*read_)(const unsigned char*) noexcept = nullptr;

  template <class C>
  static i128 read(const unsigned char* b) noexcept {
    C c;
    std::memcpy(&c, b, sizeof c);
    return static_cast<i128>(c);
  }

 public:
  template <class C>
    requires std::is_integral_v<C>
  operator C*() noexcept {  // NOLINT(misc-explicit-constructor): converts to the C pointer type
    static_assert(sizeof(C) <= sizeof(buf_));
    read_ = &read<C>;
    return ::new (static_cast<void*>(buf_)) C{};
  }
  i128 value() const noexcept { return read_ != nullptr ? read_(buf_) : 0; }
};

#ifdef BZ_FREESTANDING
#define BZ_THREAD_LOCAL
#else
#define BZ_THREAD_LOCAL thread_local
#endif

// Callback turns F, a captureless lambda that calls a Blaise function, into
// a plain function of the C pointer type Sig (spec 14). F holds nothing, so
// the pointer stays valid for the whole program and on any thread.
template <class Sig, class F>
struct Callback;

template <class R, class... A, class F>
struct Callback<R (*)(A...), F> {
  static R call(A... a) noexcept {
    if constexpr (std::is_void_v<R>) {
      (void)F{}(a...);
    } else {
      return static_cast<R>(F{}(a...));
    }
  }
};

template <class Sig, class F>
Sig callback(F /*unused*/) noexcept {
  return &Callback<Sig, F>::call;
}

// nth is what C passed in place N, from 0.
template <std::size_t N, class... A>
constexpr decltype(auto) nth(A&... a) noexcept {
  static_assert(N < sizeof...(A), "a callback clause names more than C passes");
  return std::get<N>(std::tie(a...));
}

// Set gives a variable another value while it lives.
template <class T>
class Set {
  T& what_;
  T before_;

 public:
  Set(T& what, std::type_identity_t<T> to) noexcept : what_(what), before_(what) { what = to; }
  Set(const Set&) = delete;
  Set& operator=(const Set&) = delete;
  ~Set() { what_ = before_; }
};

template <auto F>
struct Tag {};

// During is how many calls this thread is in that were given the function of T, to
// be called only until they return. What with() makes is passed as the function
// pointer, and lives as long as the expression with the call.
template <class T>
struct During {
  static inline BZ_THREAD_LOCAL unsigned calls = 0;

  template <class Sig>
  class Given {
    Sig f_;
    Set<unsigned> in_;

   public:
    explicit Given(Sig f) noexcept : f_(f), in_(calls, calls + 1) {}
    operator Sig() const noexcept { return f_; }  // NOLINT(misc-explicit-constructor)
  };

  template <class Sig>
  static Given<Sig> with(Sig f) noexcept {
    return Given<Sig>(f);
  }
};

#ifndef BZ_FREESTANDING
// Alone stops the program where a second thread comes in.
class Alone {
  std::atomic<bool>& busy_;

 public:
  Alone(std::atomic<bool>& busy, const char* what) : busy_(busy) {
    if (busy.exchange(true, std::memory_order_acquire)) trap(what);
  }
  Alone(const Alone&) = delete;
  Alone& operator=(const Alone&) = delete;
  ~Alone() { busy_.store(false, std::memory_order_release); }
};
#endif

// lent is a view of n elements of C's at p.
template <class V, class P, class N>
V lent(P* p, N n, const char* what) {
  if (I(n) < 0 || I(n) > I(PTRDIFF_MAX) || (p == nullptr && n != 0)) trap(what);
  return V(p, static_cast<std::size_t>(n));
}
