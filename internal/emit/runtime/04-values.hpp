// Generated code multiplies in 128 bits, and in a build with the sanitizers
// clang tests each such product by calling __muloti4 where it cannot see that
// the product fits. On Linux for arm64 nothing provides it unless the
// program is linked with compiler-rt, so it is provided here. Weak: a
// runtime that has it is not contradicted.
#if defined(__clang__) && defined(__ELF__) && defined(__aarch64__)
// NOLINTNEXTLINE(bugprone-reserved-identifier, cert-dcl37-c, cert-dcl51-cpp,
// readability-identifier-naming)
extern "C" [[gnu::weak, gnu::used]] inline bz::i128 __muloti4(bz::i128 a, bz::i128 b,
                                                              int* overflow) {
  bz::i128 r = 0;
  *overflow = bz::mul_exact(a, b, r) ? 0 : 1;
  if (*overflow != 0)
    r = static_cast<bz::i128>(static_cast<bz::u128>(a) * static_cast<bz::u128>(b));
  return r;
}
#endif

namespace bz {

// T is i128, or 64 bits where all values fit (emit/narrow.go), or a float: then a NaN
// gives the second argument, on every machine.
template <class T>
inline T min_(T a, T b) {
  return a < b ? a : b;
}
template <class T>
inline T max_(T a, T b) {
  return a > b ? a : b;
}
template <class T>
inline T abs_(T a) {
  return a < T{0} ? T{0} - a : a;
}
template <class T>
inline T clamp_(T x, T lo, T hi) {
  return max_(lo, min_(x, hi));
}

// The zero bits below the lowest one, or above the highest; 64 for 0. An x86-64
// that need not have tzcnt and lzcnt has instructions that leave the result as it
// was for 0, and the compiler puts a branch before them, which no processor can
// guess in what these are used for. tzcnt runs as bsf where it is not known.
inline int trailing_zeros(std::uint64_t x) {
#if defined(__x86_64__) && !defined(__BMI__) && defined(__GNUC__)
  if (__builtin_constant_p(x) == 0) {
    std::uint64_t n = 64;
    asm("rep bsfq %1, %0" : "+r"(n) : "r"(x) : "cc");
    return static_cast<int>(n);
  }
#endif
  return std::countr_zero(x);
}
inline int leading_zeros(std::uint64_t x) {
#if defined(__x86_64__) && !defined(__LZCNT__) && defined(__GNUC__)
  if (__builtin_constant_p(x) == 0) {
    std::int64_t n = -1;
    asm("bsrq %1, %0" : "+r"(n) : "r"(x) : "cc");
    return static_cast<int>(63 - n);
  }
#endif
  return std::countl_zero(x);
}

// The functions of floats.
#ifndef BZ_FREESTANDING
template <class F>
inline F fabs_(F x) {
  return std::fabs(x);
}
// whole is the whole number at or below x, held to the integer's range; 0
// for a NaN. ARM's one instruction does all of that; elsewhere a branch
// that is always taken alike is cheaper than two clamps.
template <class I, class F>
I whole_in(F x) {
  constexpr F end = -static_cast<F>(std::numeric_limits<I>::min());
  const F f = std::floor(x);
  if (f >= -end && f < end) [[likely]]
    return static_cast<I>(f);
  if (std::isnan(f)) return 0;
  return f < 0 ? std::numeric_limits<I>::min() : std::numeric_limits<I>::max();
}
#if defined(__x86_64__) && defined(__GNUC__)
#define BZ_CUT 1
// cut_int cuts x towards zero in one instruction, which is defined for any x.
inline std::int32_t cut_int(float x) {
  using V = float __attribute__((vector_size(16)));
  return __builtin_ia32_cvttss2si(V{x});
}
inline std::int64_t cut_int(double x) {
  using V = double __attribute__((vector_size(16)));
  return __builtin_ia32_cvttsd2si64(V{x});
}
#endif
inline std::int32_t whole(float x) {
#if defined(__aarch64__) && __has_builtin(__builtin_neon_vcvtms_s32_f32)
  return __builtin_neon_vcvtms_s32_f32(x);
#else
#ifdef BZ_CUT
  // Out of range, and for a NaN, the instruction gives the lowest integer.
  const std::int32_t cut = cut_int(x);
  if (cut != std::numeric_limits<std::int32_t>::min()) [[likely]]
    return cut - static_cast<std::int32_t>(static_cast<float>(cut) > x);
#endif
  return whole_in<std::int32_t>(x);
#endif
}
inline std::int64_t whole(double x) {
#if defined(__aarch64__) && __has_builtin(__builtin_neon_vcvtmd_s64_f64)
  return __builtin_neon_vcvtmd_s64_f64(x);
#else
#ifdef BZ_CUT
  const std::int64_t cut = cut_int(x);
  if (cut != std::numeric_limits<std::int64_t>::min()) [[likely]]
    return cut - static_cast<std::int64_t>(static_cast<double>(cut) > x);
#endif
  return whole_in<std::int64_t>(x);
#endif
}

template <class F>
inline F ffloor_(F x) {
#if defined(BZ_CUT) && !defined(__SSE4_1__)
  // An x86-64 has an instruction for this only since SSE4.1. From here up every
  // float is whole, and a NaN is not below it.
  constexpr F whole_from = std::is_same_v<F, float> ? 0x1p23 : 0x1p52;
  if (std::fabs(x) < whole_from) [[likely]] {
    const auto cut = static_cast<F>(cut_int(x));
    return std::copysign(cut > x ? cut - 1 : cut, x);  // the sign is for -0.0
  }
#endif
  return std::floor(x);
}
#endif

// The exact copy of append, near the end of either storage. Out of line, or
// the compiler folds it and the one-chunk copy into a call of memcpy.
[[gnu::noinline, gnu::cold]] inline void append_exact(void* to, const void* from,
                                                      std::size_t bytes) {
  std::memcpy(to, from, bytes);
}

// xs.append(s[lo..hi]) in Blaise, for a List: all of it, or nothing and
// Full, in one copy. s may be xs itself: the source [lo, hi) then
// lies below xs.len, where the copy writes, so the two never overlap.
// Always inlined: g++ calls it otherwise, and gives back the Res, of 3 bytes, by
// writing it to memory a byte at a time and loading two at once. The processor waits
// for that at each run, which was half the time LZ4 took to decode (docs/slow.md).
template <class T, std::size_t N, class S>
[[gnu::always_inline]] inline Res<Unit, Full_> append(List<T, N>& xs, const S& s, std::size_t lo,
                                                      std::size_t hi) {
  check_part(lo, hi, s.len);
  const std::size_t n = hi - lo;
  if (trust_proofs && hi * sizeof(T) > storage_bytes(s)) __builtin_unreachable();
  // Read once: after the copy the compiler could not tell that it had not
  // changed, and would load it again each time.
  const std::size_t len = xs.len;
  if (n > N - len) return Fail<Full_>{Full_::Full_};
  if constexpr (std::is_trivially_copyable_v<T>) {
    // Both sides are fixed-capacity storage, so when 16-byte chunks covering
    // the run fit in both, the run is copied a chunk at a time, past its end
    // if need be (liblz4's wild copy): the extra bytes land beyond the new
    // len, where nothing is read before it is written again. Each chunk is
    // loaded before it is stored, and reads only the source below xs.len
    // or bytes the copy itself wrote past its run, so s may be xs. A short
    // run then costs a load and a store, not a call (bench/lz4). By the builtin: g++ on
    // Ubuntu makes a checked call of memcpy, and warns of places the test below rules out.
    constexpr std::size_t chunk = 16;
    const std::size_t src_cap = storage_bytes(s);
    const std::size_t bytes = n * sizeof(T);
    const std::size_t at = len * sizeof(T);
    const std::size_t from = lo * sizeof(T);
    // A run of at most one chunk (most literal runs) is one chunk, whatever
    // its length: no loop, so no branch on the length to mispredict. A longer
    // one goes two chunks at a time.
    const std::size_t whole =
        bytes <= chunk ? chunk : (bytes + (2 * chunk) - 1) / (2 * chunk) * (2 * chunk);
    if (whole <= sizeof(xs.data) - at && whole <= src_cap - from) {
      auto* d = reinterpret_cast<unsigned char*>(xs.data) + at;
      const auto* f = reinterpret_cast<const unsigned char*>(s.data) + from;
      if (bytes <= chunk) {
        unsigned char c[chunk];
        __builtin_memcpy(c, f, chunk);
        __builtin_memcpy(d, c, chunk);
      } else {
        for (std::size_t i = 0; i < bytes; i += 2 * chunk) {
          unsigned char c[2 * chunk];
          __builtin_memcpy(c, f + i, 2 * chunk);
          __builtin_memcpy(d + i, c, 2 * chunk);
          // Or the compiler sees a memcpy in the loop and calls it, which
          // costs more than a run of a few chunks (docs/slow.md).
          __asm__("" : "+r"(i));
        }
      }
    } else if (n != 0) {
      append_exact(xs.data + len, s.data + lo, bytes);
    }
  } else {
    copy_elements(xs.data + len, s.data + lo, n);
  }
  xs.len = len + n;
  return Res<Unit, Full_>::okv(Unit{});
}
// The same for a growable list: all of it, or nothing and NoMemory. s may be
// xs itself: its elements are read where they are once the room is made.
template <class T, class S>
Res<Unit, NoMemory_> append(Vec<T>& xs, const S& s, std::size_t lo, std::size_t hi) {
  check_part(lo, hi, s.len);
  const std::size_t n = hi - lo;
  if (!xs.reserve(n)) return Fail<NoMemory_>{NoMemory_::NoMemory_};
  copy_elements(xs.data + xs.len, s.data + lo, n);
  xs.len += n;
  return Res<Unit, NoMemory_>::okv(Unit{});
}
template <class L, class S>
auto append_all(L& xs, const S& s) {
  return append(xs, s, 0, s.len);
}
// xs.reserve(n) in Blaise: room for n elements more, not filled. What is past
// the length is never read.
template <class T>
Res<Unit, NoMemory_> reserve(Vec<T>& xs, std::size_t n) {
  if (!xs.reserve(n)) return Fail<NoMemory_>{NoMemory_::NoMemory_};
  return Res<Unit, NoMemory_>::okv(Unit{});
}
// xs.append_filled(value, count: n) in Blaise: n elements more, each x.
template <class T>
Res<Unit, NoMemory_> append_filled(Vec<T>& xs, std::type_identity_t<T> x, std::size_t n) {
  if (!xs.reserve(n)) return Fail<NoMemory_>{NoMemory_::NoMemory_};
  for (std::size_t i = 0; i < n; ++i) std::construct_at(xs.data + xs.len + i, x);
  xs.len += n;
  return Res<Unit, NoMemory_>::okv(Unit{});
}
template <class T, std::size_t N>
Res<Unit, Full_> append_filled(List<T, N>& xs, std::type_identity_t<T> x, std::size_t n) {
  if (n > N - xs.len) return Fail<Full_>{Full_::Full_};
  for (std::size_t i = 0; i < n; ++i) std::construct_at(xs.data + xs.len + i, x);
  xs.len += n;
  return Res<Unit, Full_>::okv(Unit{});
}
// Copies the W bytes d before op to op, loading them all before storing.
template <std::size_t W>
inline void copy_chunk(unsigned char* op, std::size_t d) {
  unsigned char c[W];
  std::memcpy(c, op - d, W);
  std::memcpy(op, c, W);
}
// repeat writes n bytes at op, each the byte d before it: the last d bytes
// over and over. What is written doubles what there is to copy from, so a
// long run is a few large copies; done stays a multiple of d until the last
// one, so the pattern continues.
inline void repeat(unsigned char* op, std::size_t d, std::size_t n) {
  if (d == 1) {
    if (n != 0) std::memset(op, op[-1], n);
    return;
  }
  const unsigned char* const from = op - d;
  for (std::size_t done = 0; done < n;) {
    const std::size_t step = std::min(d + done, n - done);
    std::memcpy(op + done, from, step);
    done += step;
  }
}
template <class T>
Res<Unit, NoMemory_> append_back(Vec<T>& xs, std::size_t distance, std::size_t n) {
  if constexpr (!trust_proofs) {
    if (distance == 0 || distance > xs.len) trap("append_back distance out of range");
  }
  if (!xs.reserve(n)) return Fail<NoMemory_>{NoMemory_::NoMemory_};
  if constexpr (std::is_trivially_copyable_v<T>) {
    auto* op = reinterpret_cast<unsigned char*>(xs.data + xs.len);
    const std::size_t d = distance * sizeof(T);
    const std::size_t bytes = n * sizeof(T);
    const std::size_t room = (xs.cap - xs.len) * sizeof(T);
    // As for a List: a short match is a fixed number of chunks, which may
    // run past the new length, and a longer one a loop of them.
    if (d >= 8 && bytes <= 24 && room >= 24) {
      copy_chunk<8>(op, d);
      copy_chunk<8>(op + 8, d);
      copy_chunk<8>(op + 16, d);
    } else if (d == 1 && bytes >= 64) {
      std::memset(op, op[-1], bytes);  // one byte over and over: to make room
    } else if (d >= 16 && bytes + 16 <= room) {
      for (std::size_t i = 0; i < bytes; i += 16) copy_chunk<16>(op + i, d);
    } else {
      repeat(op, d, bytes);
    }
  } else {
    for (std::size_t i = 0; i < n; i++)
      std::construct_at(xs.data + xs.len + i, xs.data[xs.len - distance + i]);
  }
  xs.len += n;
  return Res<Unit, NoMemory_>::okv(Unit{});
}

// xs.truncate(n) in Blaise: keeps the first n elements. n <= xs.len is
// proven by the checker.
template <class L>
void truncate(L& xs, std::size_t n) {
  if (n > xs.len) trap("truncate beyond the length");
  xs.len = n;
}

// xs.append_back(distance, count: n) in Blaise: appends n elements copied
// from distance elements before the end, in order, so a distance shorter
// than n repeats the last distance elements (an LZ77 match). All of it, or
// nothing and Full. distance is proven in 1..=xs.len, so it is tested only
// where proofs are not trusted.
//
// When the capacity has 16 bytes of room past the run, it is copied in
// fixed-size chunks, as liblz4 copies a match: 16 bytes at a time when the
// distance is at least 16, 8 when at least 8, each chunk loaded before it
// is stored and lying wholly below where it is stored, so it reads only
// bytes already in place. A shorter distance is copied a byte at a time for
// 8 bytes; the pattern then repeats with period D, the least multiple of
// the distance that is at least 8, whose source lies within the bytes
// already written, and the rest is copied 8 at a time from D back. The
// chunks may run past the new len, where nothing is read before it is
// written again (the wild copy of append).
// The exact copy, an element at a time: near the end of the capacity, and
// for elements that are not plain bytes. Out of line, so the fast path
// inlines at every match.
template <class T, std::size_t N>
[[gnu::noinline, gnu::cold]] void append_back_exact(List<T, N>& xs, std::size_t distance,
                                                    std::size_t n) {
  for (std::size_t i = 0; i < n; i++) xs.data[xs.len + i] = xs.data[xs.len - distance + i];
  xs.len += n;
}
// For a distance below 8, its least multiple that is at least 8.
inline constexpr std::uint8_t whole_period[8] = {8, 8, 8, 9, 8, 10, 12, 14};
// The rest of append_back's cases, in one place: inlined at every match they
// made LZ4's decoding loop too long to lay out well (docs/slow.md).
template <class T, std::size_t N>
[[gnu::noinline]] void append_back_near(List<T, N>& xs, std::size_t distance, std::size_t n) {
  const std::size_t len = xs.len;
  const std::size_t bytes = n * sizeof(T);
  const std::size_t at = len * sizeof(T);
  const std::size_t room = sizeof(xs.data) - at;
  auto* op = reinterpret_cast<unsigned char*>(xs.data) + at;
  std::size_t d = distance * sizeof(T);
  if (bytes + 16 <= room) {
    unsigned char* const end = op + bytes;
    if (d < 8) {
      for (int k = 0; k < 8; k++) op[k] = op[k - static_cast<std::ptrdiff_t>(d)];
      op += 8;
      d = whole_period[d];
    }
    if (d >= 16) {
      for (; op < end; op += 16) copy_chunk<16>(op, d);
    } else {
      for (; op < end; op += 8) copy_chunk<8>(op, d);
    }
    xs.len = len + n;
    return;
  }
  append_back_exact(xs, distance, n);
}
template <class T, std::size_t N>
[[gnu::always_inline]] inline Res<Unit, Full_> append_back(List<T, N>& xs, std::size_t distance,
                                                           std::size_t n) {
  if constexpr (!trust_proofs) {
    if (distance == 0 || distance > xs.len) trap("append_back distance out of range");
  }
  const std::size_t len = xs.len;  // read once, as in append
  if (n > N - len) return Fail<Full_>{Full_::Full_};
  if constexpr (std::is_trivially_copyable_v<T>) {
    const std::size_t bytes = n * sizeof(T);
    const std::size_t at = len * sizeof(T);
    const std::size_t room = sizeof(xs.data) - at;
    auto* op = reinterpret_cast<unsigned char*>(xs.data) + at;
    const std::size_t d = distance * sizeof(T);
    // A short match (LZ4's are mostly 4 to 18 bytes) is copied in a fixed
    // number of chunks, with no loop and no test of the distance beyond 8:
    // those are the branches that would be mispredicted. Up to 18 and not
    // 24: a longer one has its length in more bytes, a branch the decoder
    // has taken already, and this one then goes the same way.
    if (room >= 24 && bytes <= 18 && d >= 8) {
      copy_chunk<8>(op, d);
      copy_chunk<8>(op + 8, d);
      copy_chunk<8>(op + 16, d);
      xs.len = len + n;
      return Res<Unit, Full_>::okv(Unit{});
    }
    if (d >= 16 && bytes + 32 <= room) {
      for (unsigned char* const end = op + bytes; op < end; op += 32) {
        copy_chunk<16>(op, d);
        copy_chunk<16>(op + 16, d);
      }
      xs.len = len + n;
      return Res<Unit, Full_>::okv(Unit{});
    }
    append_back_near(xs, distance, n);
    return Res<Unit, Full_>::okv(Unit{});
  }
  append_back_exact(xs, distance, n);
  return Res<Unit, Full_>::okv(Unit{});
}

template <class>
inline constexpr bool is_text = false;
template <std::size_t N>
inline constexpr bool is_text<Text<N>> = true;

// A list or an array, or a temporary one (a call's result): c.data[i] names
// the element either way, valid to the end of the full expression.
template <class C>
  requires(!is_text<std::remove_cvref_t<C>>)
inline auto& at(C&& c, std::size_t i) {
  if constexpr (!trust_proofs) {
    if (i >= c.len) trap("index out of bounds");
  }
  return c.data[i];
}
template <std::size_t N>
inline std::uint8_t at(const Text<N>& t, std::size_t i) {
  if constexpr (!trust_proofs) {
    if (i >= t.len) trap("text index out of bounds");
  }
  return static_cast<std::uint8_t>(t.data[i]);
}

// Byte reads and writes. The checker proves at + width <= len before any
// of these runs; span() checks it once per call, not once per byte, in the
// builds that check proofs, and then the bytes are reached directly.
template <std::size_t W, class B>
inline auto* span(B& b, std::size_t at) {
  if constexpr (!trust_proofs) {
    if (at > b.len || b.len - at < W) trap("byte access out of bounds");
  }
  return &b.data[at];
}
inline std::uint16_t swap_(std::uint16_t v) { return __builtin_bswap16(v); }
inline std::uint32_t swap_(std::uint32_t v) { return __builtin_bswap32(v); }
inline std::uint64_t swap_(std::uint64_t v) { return __builtin_bswap64(v); }

// Each value moves as one unaligned load or store of its width (memcpy, which
// compilers turn into a single instruction), byte-swapped when the wire order
// is not the machine's. Byte by byte, a decoder's wide reads of the bytes the
// encoder just stored singly could not be forwarded from the store buffer
// (bench/inputwire).
template <class U, bool Big, class B>
inline U read(const B& b, std::size_t at) {
  U v;
  std::memcpy(&v, span<sizeof v>(b, at), sizeof v);
  return Big == (std::endian::native == std::endian::big) ? v : swap_(v);
}
template <class U, bool Big, class B, class V>
inline void write(B& b, std::size_t at, V value) {
  auto v = static_cast<U>(value);
  if (Big != (std::endian::native == std::endian::big)) v = swap_(v);
  std::memcpy(span<sizeof v>(b, at), &v, sizeof v);
}

// modular_add and the others: arithmetic modulo 2^n by intent, in the
// type's own unsigned width (a hash, a checksum), never counted as a site.
template <class S, class A, class B>
inline S modular(Op op, A a, B b) {
  using U = std::make_unsigned_t<S>;
  // At least unsigned int: a U16 product would otherwise be promoted to
  // int and could overflow it.
  using W = std::conditional_t<(sizeof(U) < sizeof(unsigned)), unsigned, U>;
  const auto x = static_cast<W>(static_cast<U>(a));
  const auto y = static_cast<W>(static_cast<U>(b));
  switch (op) {
    case Op::Add: return static_cast<S>(static_cast<U>(x + y));
    case Op::Sub: return static_cast<S>(static_cast<U>(x - y));
    case Op::Mul: return static_cast<S>(static_cast<U>(x * y));
    case Op::Div: break;
  }
  trap("modular_div");
}

// c + n on a Count: n is at most a U32, so 2^64 takes 2^32 additions of
// the largest amount. Past it the program stops, as on a hardware fault.
inline std::uint64_t count_add(i128 a, i128 b) {
  const i128 s = a + b;
  if (s > static_cast<i128>(UINT64_MAX)) trap("Count passed 2^64");
  return static_cast<std::uint64_t>(s);
}

// IEEE 754 bit patterns: a reinterpretation, never a conversion.
inline std::uint32_t f32_bits(float x) { return std::bit_cast<std::uint32_t>(x); }
inline std::uint64_t f64_bits(double x) { return std::bit_cast<std::uint64_t>(x); }
template <class V>
inline float f32_from_bits(V bits) {
  return std::bit_cast<float>(static_cast<std::uint32_t>(bits));
}
template <class V>
inline double f64_from_bits(V bits) {
  return std::bit_cast<double>(static_cast<std::uint64_t>(bits));
}
// Two's complement reinterpretation, one cast each way (defined behaviour
// since C++20). The checker has proven the argument is in the type's range,
// so the first cast is exact. Branchless, unlike `if x < 0 { x + 65536 }`,
// whose data-dependent branch cost the input_wire port a misprediction per
// field under GCC (bench/inputwire).
template <class S, class U, class V>
constexpr U recast(V x) {
  return static_cast<U>(static_cast<S>(x));
}

// ------------------------------------------------------------------ describe

// Payload renderers used by the generated describe functions.
inline void put(Text<128>& t, i128 v) {
  char buf[48];
  std::size_t at = sizeof buf;
  const bool neg = v < 0;
  u128 u = neg ? static_cast<u128>(-(v + 1)) + 1 : static_cast<u128>(v);
  do {
    buf[--at] = static_cast<char>('0' + static_cast<int>(u % 10));
    u /= 10;
  } while (u != 0);
  if (neg) buf[--at] = '-';
  t.append(std::string_view(buf + at, sizeof buf - at));
}
template <std::size_t N>
inline void put(Text<128>& t, const Text<N>& s) {
  t.append("\"");
  t.append(s.view());
  t.append("\"");
}
inline void put(Text<128>& t, bool b) { t.append(b ? "true" : "false"); }
#ifndef BZ_FREESTANDING
// put_float writes x in the shortest form that reads back as the same
// value, with a ".0" when it would otherwise look like an integer.
template <class F>
void put_float(Text<128>& t, F x) {
  if (std::isnan(x)) {
    t.append("nan");
    return;
  }
  if (std::isinf(x)) {
    t.append(x < 0 ? "-inf" : "inf");
    return;
  }
  char buf[40];
  int n = 0;
  for (int p = 1; p <= std::numeric_limits<F>::max_digits10; p++) {
    n = std::snprintf(buf, sizeof buf, "%.*g", p, static_cast<double>(x));
    if constexpr (std::is_same_v<F, float>) {
      if (std::strtof(buf, nullptr) == x) break;
    } else {
      if (std::strtod(buf, nullptr) == x) break;
    }
  }
  const std::string_view s(buf, static_cast<std::size_t>(n));
  t.append(s);
  if (s.find_first_of(".en") == std::string_view::npos) t.append(".0");
}
#endif
// describe(n) and describe(b): an integer in decimal, a Bool as true/false.
inline Text<128> describe_value(i128 v) {
  Text<128> t;
  put(t, v);
  return t;
}
inline Text<128> describe_value(bool b) {
  Text<128> t;
  put(t, b);
  return t;
}

// ------------------------------------------------------------------ device registers

// mmio_load and mmio_store read and write a register of a device (std.mmio).
// Each is one access of the register's width, never left out, repeated or
// moved across another. What the device did before a load is seen by what
// follows it, and memory written before a store is seen by the device.
template <class T>
inline T mmio_load(std::uint64_t at) noexcept {
  // NOLINTNEXTLINE(cppcoreguidelines-pro-type-reinterpret-cast,performance-no-int-to-ptr)
  const T v = *reinterpret_cast<const volatile T*>(static_cast<std::uintptr_t>(at));
#ifdef __aarch64__
  __asm__ volatile("dmb oshld" ::: "memory");
#else
  __asm__ volatile("" ::: "memory");
#endif
  return v;
}
template <class T>
inline void mmio_store(std::uint64_t at, T v) noexcept {
#ifdef __aarch64__
  __asm__ volatile("dmb oshst" ::: "memory");
#else
  __asm__ volatile("" ::: "memory");
#endif
  // NOLINTNEXTLINE(cppcoreguidelines-pro-type-reinterpret-cast,performance-no-int-to-ptr)
  *reinterpret_cast<volatile T*>(static_cast<std::uintptr_t>(at)) = v;
}

// ------------------------------------------------------------------ hidden events

enum class Hid : std::uint8_t { Fallback, Leave };

#ifdef BZ_FREESTANDING
// With no stream to write to, a site only counts its hits.
struct Site {
  constexpr Site(const char* w, Hid k) noexcept : where(w), kind(k) {}
  const char* where;
  Hid kind;
  std::atomic<unsigned long> hits{0};
};
template <class E>
inline void replaced(Site& site, const E& /*e*/) {
  site.hits.fetch_add(1, std::memory_order_relaxed);
}
#else

// A site is a place in the source where the program carries on past a
// problem instead of failing: an else proven never to run that ran (it
// cannot, unless the checker is wrong). Each site counts its hits; the test runner lists them under
// each test, and BLAISE_TRACE prints them as they happen (fallback,leave, all) or as a table when
// the program ends (summary).
struct Site {
  // constexpr, so each call site's static Site is constant-initialised and
  // reading it costs no thread-safe initialisation guard; generated code
  // declares them constinit, so a member that breaks this fails to compile.
  // The guard's code made the rtp_timestamp port's unwrap too big to inline
  // (bench/rtpunwrap).
  constexpr Site(const char* w, Hid k) noexcept : where(w), kind(k) {}
  const char* where;
  Hid kind;
  // Atomic so that a repeat hit is counted without taking sites_mu (see
  // again); trace is set, before hits, at the first hit after a reset.
  std::atomic<unsigned long> hits{0};
  std::atomic<bool> trace{false};
  Site* next = nullptr;
  bool linked = false;
  Text<128> first{Text<128>::Zeroed{}};  // what happened on the first hit
};

inline Site* sites = nullptr;
// sites_mu guards the list and the counts: tasks run on threads.
inline std::mutex sites_mu;

constexpr unsigned trace_summary = 1U << 6U;

inline unsigned trace_flags() {
  static const unsigned flags = [] {
    const char* v = std::getenv("BLAISE_TRACE");
    if (v == nullptr) return 0U;
    unsigned f = 0;
    std::string_view s(v);
    while (!s.empty()) {
      const std::size_t c = s.find(',');
      const std::string_view w = s.substr(0, c);
      if (w == "fallback") f |= 1U;
      if (w == "leave") f |= 2U;
      if (w == "summary") f |= trace_summary;
      if (w == "all" || w == "1") f |= 3U;
      s = c == std::string_view::npos ? std::string_view() : s.substr(c + 1);
    }
    return f;
  }();
  return flags;
}

inline void hidden(Site& s, const Text<128>& what) {
  const std::scoped_lock lock(sites_mu);
  if (!s.linked) {
    s.linked = true;  // appended, so reports follow the order of first hits
    Site** at = &sites;
    while (*at != nullptr) at = &(*at)->next;
    *at = &s;
  }
  const bool tr = (trace_flags() & (1U << static_cast<unsigned>(s.kind))) != 0;
  if (s.hits.load(std::memory_order_relaxed) == 0) {
    s.first = what;
    s.trace.store(tr, std::memory_order_relaxed);
  }
  s.hits.fetch_add(1, std::memory_order_release);
  if (tr) {
    const std::string_view v = what.view();
    std::fprintf(stderr, "blaise: %s: %.*s\n", s.where, static_cast<int>(v.size()), v.data());
  }
}

// again counts a repeat hit at a site without describing it, and says
// whether it did: the first hit since the last reset_sites is recorded by
// hidden, as is every hit when BLAISE_TRACE prints each event of the site's
// kind. Describing every hit, under sites_mu, made a hash that wrapped on
// nearly every call 30 times slower (bench/lz4).
inline bool again(Site& s) noexcept {
  if (s.hits.load(std::memory_order_acquire) == 0 || s.trace.load(std::memory_order_relaxed))
    return false;
  s.hits.fetch_add(1, std::memory_order_relaxed);
  return true;
}

// report_sites prints every site hit since the last reset_sites, with a
// prefix on each line, and returns how many there were.
inline int report_sites(std::FILE* out, const char* prefix) {
  const std::scoped_lock lock(sites_mu);
  int n = 0;
  for (const Site* s = sites; s != nullptr; s = s->next) {
    const unsigned long hits = s->hits.load(std::memory_order_relaxed);
    if (hits == 0) continue;
    n++;
    const std::string_view v = s->first.view();
    std::fprintf(out, "%s%s: %.*s", prefix, s->where, static_cast<int>(v.size()), v.data());
    if (hits > 1) std::fprintf(out, " (%lu times)", hits);
    std::fprintf(out, "\n");
  }
  return n;
}

inline void reset_sites() {
  const std::scoped_lock lock(sites_mu);
  for (Site* s = sites; s != nullptr; s = s->next) s->hits.store(0, std::memory_order_relaxed);
}

// replaced records a failure an else branch replaced by a value (a fallback)
// or turned into a return, break or continue (a leave); the site's kind says
// which.
template <class E>
inline void replaced(Site& site, const E& e) {
  if (again(site)) return;
  Text<128> t;
  t.append(site.kind == Hid::Leave ? "else left on " : "else replaced ");
  t.append(describe(e).view());
  hidden(site, t);
}

// ------------------------------------------------------------------ capabilities

struct EnvPair {
  std::string_view name, value;
};

// Env is either the process environment or a fixed table built by Env.of.
struct Env {
  const EnvPair* pairs = nullptr;
  std::size_t n = 0;
  bool real = false;

  std::optional<std::string_view> get(std::string_view name) const {
    if (!real) {
      for (std::size_t i = 0; i < n; i++)
        if (pairs[i].name == name) return pairs[i].value;
      return std::nullopt;
    }
    char key[256];
    if (name.size() >= sizeof key || name.find('\0') != std::string_view::npos) return std::nullopt;
    std::memcpy(key, name.data(), name.size());
    key[name.size()] = 0;
    const char* v = std::getenv(key);
    if (v == nullptr) return std::nullopt;
    return std::string_view(v);
  }
};

// parse_int accepts an optional '-' and decimal digits, nothing else.
inline bool parse_int(std::string_view s, i128 lo, i128 hi, i128& out) {
  std::size_t i = 0;
  bool neg = false;
  if (i < s.size() && s[i] == '-') {
    neg = true;
    i++;
  }
  if (i == s.size()) return false;
  u128 digits = 0;
  for (; i < s.size(); i++) {
    const char c = s[i];
    if (c < '0' || c > '9') return false;
    digits = (digits * 10) + static_cast<unsigned>(c - '0');
    if (digits > (u128{1} << 65U)) return false;  // already out of any range
  }
  i128 v = static_cast<i128>(digits);
  if (neg) v = -v;
  if (v < lo || v > hi) return false;
  out = v;
  return true;
}

// parse gives what the variable holds in its second argument, or false.
template <class T, class P>
Res<T, EnvError_> env_enum(const Env& env, std::string_view name, P parse) {
  const auto v = env.get(name);
  if (!v) return Fail<EnvError_>{EnvError_::Absent_};
  T x{};
  if (!parse(*v, x)) return Fail<EnvError_>{EnvError_::Invalid_};
  return Res<T, EnvError_>::okv(x);
}

template <class S>
Res<S, EnvError_> env_int(const Env& env, std::string_view name, i128 lo, i128 hi) {
  return env_enum<S>(env, name, [&](std::string_view v, S& x) {
    i128 r = 0;
    const bool ok = parse_int(v, lo, hi, r);
    x = static_cast<S>(r);
    return ok;
  });
}

// env_text reads Text[max N], which must be valid UTF-8.
template <std::size_t N>
Res<Text<N>, EnvError_> env_text(const Env& env, std::string_view name) {
  return env_enum<Text<N>>(env, name, [](std::string_view v, Text<N>& x) {
    const bool ok = v.size() <= N && valid_utf8(v);
    if (ok) x.set(v);
    return ok;
  });
}

inline Res<bool, EnvError_> env_bool(const Env& env, std::string_view name) {
  return env_enum<bool>(env, name, [](std::string_view v, bool& x) {
    x = v == "true";
    return x || v == "false";
  });
}

// Out writes best effort and never fails.
struct Out {
  std::FILE* f = nullptr;
  template <std::size_t N>
  void write(const Text<N>& t) const {
    put(t.data, t.len);
  }
  void write(Slice<std::uint8_t> b) const { put(b.data, b.len); }
  // The line and its newline are written under the stream's lock, so
  // that a line another thread writes never lands inside it (13.2).
  template <std::size_t N>
  void write_line(const Text<N>& t) const {
    line(t.data, t.len);
  }
  void write_line(Slice<std::uint8_t> b) const { line(b.data, b.len); }

 private:
  void put(const void* p, std::size_t n) const {
    if (f != nullptr && n != 0) std::fwrite(p, 1, n, f);
  }
  void line(const void* p, std::size_t n) const {
    if (f == nullptr) return;
#ifdef _WIN32
    _lock_file(f);
#else
    flockfile(f);
#endif
    put(p, n);
    std::fputc('\n', f);
    std::fflush(f);  // a line is seen when it is written, by a pipe or a log too
#ifdef _WIN32
    _unlock_file(f);
#else
    funlockfile(f);
#endif
  }
};

struct Args {
  int n = 0;
  char** v = nullptr;
};
// The real clock, or in a test one built by Clock.fixed that always gives `at`.
struct Clock {
  bool fixed = false;
  std::uint64_t at = 0;
};
struct Net {};
struct Fs {};
// What of Fs changes nothing, which a task may have: an Fs is one.
struct FsRead {
  FsRead() = default;
  FsRead(Fs /*unused*/) noexcept {}  // NOLINT(misc-explicit-constructor)
};

struct System {
  Env env_;
  Args args_;
  Clock clock_;
  Net net_;
  Fs fs_;
  Out stdout_;
  Out stderr_;

  static System real() {
    System s;
    s.env_.real = true;
    s.stdout_.f = stdout;
    s.stderr_.f = stderr;
    return s;
  }
};

#endif  // BZ_FREESTANDING

// ------------------------------------------------------------------ tables

// Id names one row: a slot and the generation the slot had when the row was
// inserted. Generations start at 1, so a zero Id is never live.
template <class Tag>
struct Id {
  std::uint32_t slot = 0;
  std::uint32_t gen = 0;
  bool operator==(const Id&) const = default;
};

// ---------------------------------------------------------------- hash_of

// hash_two mixes two words so that every bit of each reaches every bit of
// the result: the halves of a 128-bit product, as wyhash does.
constexpr std::uint64_t hash_two(std::uint64_t a, std::uint64_t b) {
  const u128 m = static_cast<u128>(a ^ 0xA0761D6478BD642FULL) * (b ^ 0xE7037ED1A0B428DBULL);
  return static_cast<std::uint64_t>(m) ^ static_cast<std::uint64_t>(m >> 64U);
}

inline std::uint64_t hash_bytes(const char* p, std::size_t n) {
  std::uint64_t h = n;
  std::uint64_t w = 0;
  for (; n >= 8; n -= 8, p += 8) {
    std::memcpy(&w, p, 8);
    h = hash_two(h, w);
  }
  w = 0;
  if (n > 0) std::memcpy(&w, p, n);
  return hash_two(h, w);
}

// hash_of(x) of Blaise: equal values have equal hashes, whatever C++ type
// holds them. A record or an enum with values has a hash_value of its own.
template <class T>
std::uint64_t hash_of(const T& x) {
  if constexpr (std::is_enum_v<T> || std::is_integral_v<T> || std::is_same_v<T, i128>) {
    return hash_two(static_cast<std::uint64_t>(x), 0);
  } else if constexpr (requires { x.view(); }) {
    const std::string_view s = x.view();
    return hash_bytes(s.data(), s.size());
  } else if constexpr (requires {
                         x.slot;
                         x.gen;
                       }) {
    return hash_two(x.slot, x.gen);
  } else if constexpr (requires { x.has_value(); }) {
    return x ? hash_two(hash_of(*x), 1) : 0;
  } else if constexpr (requires {
                         x.data;
                         x.len;
                       }) {
    std::uint64_t h = x.len;
    for (std::size_t i = 0; i < x.len; i++) h = hash_two(h, hash_of(x.data[i]));
    return h;
  } else {
    return hash_value(x);
  }
}

template <class V>
std::uint64_t hash_variant(const V& v) {
  return std::visit(
      [&](const auto& t) {
        std::uint64_t h = v.index();
        std::apply([&](const auto&... x) { ((h = hash_two(h, hash_of(x))), ...); }, t);
        return h;
      },
      v);
}

// A listener and a connection (spec 12.1) are named as rows are: by a slot
// and a generation in the table of sockets the runtime keeps.
struct Listener_tag;
struct Conn_tag;
using Listener_ = Id<Listener_tag>;
using Conn_ = Id<Conn_tag>;

#ifndef BZ_FREESTANDING
// clock_millis is clock.millis(): milliseconds since the first reading, on
// a clock that only goes forward.
inline std::uint64_t clock_millis(const Clock& c) {
  if (c.fixed) return c.at;
  static const auto start = std::chrono::steady_clock::now();
  const auto d = std::chrono::steady_clock::now() - start;
  return static_cast<std::uint64_t>(
      std::chrono::duration_cast<std::chrono::milliseconds>(d).count());
}

#endif

// Ref is the optional row view returned by get and edit.
template <class R>
struct Ref {
  R* p = nullptr;
  bool has_value() const { return p != nullptr; }
  R& operator*() const { return *p; }
};

// commit touches every page of an object without changing it, so the
// machine has to give the memory now. A program that commits at startup
// (project.toml, `commit = "startup"`) calls it for each table and state
// before main: if the memory is not there, the program ends here, before it
// has done anything, and not at whichever insert first reaches a new page.
inline void commit(void* at, std::size_t size) noexcept {
  volatile unsigned char* p = static_cast<unsigned char*>(at);
  for (std::size_t i = 0; i < size; i += 4096) p[i] = p[i];
  if (size != 0) p[size - 1] = p[size - 1];
}

// commit_stack does the same for the `size` bytes of stack below the
// caller, from the top down, the order in which a stack is allowed to grow.
[[gnu::noinline]] inline void commit_stack(std::size_t size) noexcept {
  volatile unsigned char* p = static_cast<unsigned char*>(__builtin_alloca(size));
  for (std::size_t i = size; i > 4096; i -= 4096) p[i - 1] = 0;
  if (size != 0) p[0] = 0;
}

#ifndef BZ_FREESTANDING
// stack_scale is how much larger than stack_max the stack may be as
// compiled: the address sanitizer's frames carry redzones and share no
// slots (emit.SanitizerScale).
#ifdef __SANITIZE_ADDRESS__
inline constexpr std::size_t stack_scale = 8;
#elif defined(__has_feature)
#if __has_feature(address_sanitizer)
inline constexpr std::size_t stack_scale = 8;
#else
inline constexpr std::size_t stack_scale = 1;
#endif
#else
inline constexpr std::size_t stack_scale = 1;
#endif

// thread_limit is the stack a thread's frames are checked to fit in, as
// compiled (emit.CheckStack), for stack_max `stack`; thread_size is the
// stack the thread is given: twice that limit, and 1 MiB more for the
// frames no .su file shows, the runtime's, the C library's and foreign
// code's (emit.StackSlack). A guard of the limit's size lies below it, so
// that no frame steps over the guard into another thread's memory.
inline std::size_t thread_limit(std::size_t stack) noexcept {
  return ((stack * stack_scale) + 65535) & ~std::size_t{65535};
}
inline std::size_t thread_size(std::size_t stack) noexcept {
  return ((2 * thread_limit(stack)) + (std::size_t{1} << 20U) + 65535) & ~std::size_t{65535};
}

// leave ends the program with code. A program that starts tasks ends with
// _Exit once its streams are flushed: a task left running (join within: 0)
// keeps running until the program ends (13.1), and the destructors of
// tables, states and child processes must not run under it.
inline int leave(int code) noexcept {
#ifdef BZ_TASKS
#ifdef BZ_TERM
  term::restore();
#endif
  std::fflush(nullptr);
  std::_Exit(code);
#else
  return code;
#endif
}

// check_main_stack stops the program before main when the main thread's
// stack, which the system sizes (ulimit -s), cannot hold the limit its
// frames were checked against as compiled (stack_max, at most BZ_MAIN_CAP)
// and 256 KiB for the C library. On Windows the executable names the size
// of the first thread's stack (emit.WindowsStackFlag): nothing to check.
inline void check_main_stack() noexcept {
#if defined(BZ_STACK_MAX) && defined(BZ_MAIN_CAP) && !defined(_WIN32)
  const std::size_t limit = std::min<std::size_t>(BZ_STACK_MAX * stack_scale, BZ_MAIN_CAP);
  const std::size_t need = limit + (std::size_t{256} << 10);
  struct rlimit r{};
  if (getrlimit(RLIMIT_STACK, &r) == 0 && r.rlim_cur != RLIM_INFINITY &&
      r.rlim_cur < static_cast<rlim_t>(need)) {
    std::fprintf(
        stderr,
        "blaise: the main thread's stack is %llu bytes, and this program needs %llu "
        "(its frames' limit %llu and 256 KiB for the C library); raise it with ulimit -s\n",
        static_cast<unsigned long long>(r.rlim_cur), static_cast<unsigned long long>(need),
        static_cast<unsigned long long>(limit));
    std::exit(70);
  }
#endif
}

#endif  // BZ_FREESTANDING

// Table stores up to N rows. Rows are kept row by row; free slots form a
// stack so insert and remove are O(1). Scans visit slots in index order.
//
// A table touches only the slots it has used: `high` is one past the
// highest slot ever taken, and nothing at or above it has been written.
// So a table declared far larger than what it holds costs address space,
// not memory: the pages above `high` are never committed.
template <class Row, class IdT, std::size_t N>
struct Table {
  // A slot holds its generation and its row side by side, so that testing
  // an Id and reading the row it names cost one cache miss, not two. The
  // generation is odd while a row is in the slot, and even while it is free.
  // The row is in a union, which constructs nothing: it is constructed on
  // insert, so declaring the table touches no slot.
  struct Slot {
    std::uint32_t gen;
    union {
      Row row;
    };
    Slot() noexcept {}  // NOLINT(modernize-use-equals-default): the row stays unconstructed
    ~Slot() {}          // NOLINT(modernize-use-equals-default): Table destroys the row
    Slot(const Slot&) = delete;
    Slot& operator=(const Slot&) = delete;
  };
  // Aligned to a cache line: a slot of 64 or 128 bytes then never straddles
  // more lines than its size needs.
  alignas(64) Slot slots[N == 0 ? 1 : N];
  std::uint32_t free_[N == 0 ? 1 : N];  // slots given back, last on top
  std::size_t nfree = 0;
  std::size_t high = 0;
  std::size_t len = 0;

  Table() noexcept {}  // NOLINT(modernize-use-equals-default): the arrays stay untouched
  Table(const Table&) = delete;
  Table& operator=(const Table&) = delete;
  ~Table() { reset(); }

  void reset() {
    for (std::size_t i = 0; i < high; ++i)
      if (in_use(i)) std::destroy_at(&slots[i].row);
    nfree = 0;
    high = 0;
    len = 0;
  }

  Row& row(std::size_t s) { return slots[s].row; }
  std::uint32_t gen(std::size_t s) const { return slots[s].gen; }
  bool in_use(std::size_t s) const { return (slots[s].gen & 1U) != 0; }
  // An odd id.gen matches only a slot in use; it also keeps the zero Id,
  // and a slot whose generation wrapped to 0, from ever matching.
  bool live(IdT id) const {
    return id.slot < high && (id.gen & 1U) != 0 && slots[id.slot].gen == id.gen;
  }

  // A slot given back is taken before a new one, the last given back
  // first; new ones are taken in index order.
  std::optional<IdT> insert(Row r) {
    std::uint32_t s;
    if (nfree != 0) {
      s = free_[--nfree];
      ++slots[s].gen;
    } else if (high < N) {
      s = static_cast<std::uint32_t>(high++);
      slots[s].gen = 1;
    } else {
      return std::nullopt;
    }
    std::construct_at(&slots[s].row, std::move(r));
    ++len;
    return IdT{s, slots[s].gen};
  }

  Ref<const Row> get(IdT id) const { return {live(id) ? &slots[id.slot].row : nullptr}; }
  Ref<Row> edit(IdT id) { return {live(id) ? &slots[id.slot].row : nullptr}; }
  const Row& at(IdT id) const {
    if (!live(id)) trap("row ID not live");
    return slots[id.slot].row;
  }
  Row& edit_at(IdT id) {
    if (!live(id)) trap("row ID not live");
    return slots[id.slot].row;
  }

  void drop(std::uint32_t s) {
    std::destroy_at(&slots[s].row);
    ++slots[s].gen;
    free_[nfree++] = s;
    --len;
  }

  Res<Unit, Stale_> remove(IdT id) {
    if (!live(id)) return Fail<Stale_>{Stale_::Stale_};
    drop(id.slot);
    return Res<Unit, Stale_>::okv(Unit{});
  }

  // t.drop(id) in Blaise: remove for a row that may be gone already.
  void discard(IdT id) {
    if (live(id)) drop(id.slot);
  }

  template <class P>
  std::optional<IdT> find(P pred) const {
    for (std::uint32_t s = 0; s < high; ++s)
      if (in_use(s) && pred(slots[s].row)) return IdT{s, slots[s].gen};
    return std::nullopt;
  }

  template <class P>
  std::size_t remove_where(P pred) {
    std::size_t n = 0;
    for (std::uint32_t s = 0; s < high; ++s)
      if (in_use(s) && pred(static_cast<const Row&>(slots[s].row))) {
        drop(s);
        ++n;
      }
    return n;
  }
};

// Depth counts the active frames of a recursive function.
struct DepthGuard {
  int& d;
  explicit DepthGuard(int& x) : d(x) { ++d; }
  ~DepthGuard() { --d; }
};

// pick is std.math.bits.pick: a where yes holds, else b, without a branch.
inline std::uint64_t pick(bool yes, std::uint64_t a, std::uint64_t b) {
#if __has_builtin(__builtin_unpredictable)
  return __builtin_unpredictable(static_cast<long>(yes)) != 0 ? a : b;
#else
  return yes ? a : b;
#endif
}

// reversed is x with its lowest bit highest (std.math.bits).
inline std::uint32_t reversed(std::uint32_t x) {
#ifdef __clang__
  return __builtin_bitreverse32(x);
#else
  x = ((x >> 1U) & 0x55555555U) | ((x & 0x55555555U) << 1U);
  x = ((x >> 2U) & 0x33333333U) | ((x & 0x33333333U) << 2U);
  x = ((x >> 4U) & 0x0F0F0F0FU) | ((x & 0x0F0F0F0FU) << 4U);
  return __builtin_bswap32(x);
#endif
}
