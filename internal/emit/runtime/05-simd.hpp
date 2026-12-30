#ifdef BZ_SIMD
// ------------------------------------------------------------------ simd

// std.simd: sixteen bytes at a time. Each operation is the processor's own on
// ARM and x86-64, and a loop where BZ_SIMD_PLAIN is defined: in a kernel,
// which does not save vector registers, and to test the others against.
namespace simd {
#ifndef BZ_SIMD_PLAIN
#ifdef __aarch64__
#define BZ_ARM 1
#elif defined(__x86_64__)
#define BZ_X86 1
// Registers of 32 bytes. MinGW's GCC keeps one on a stack that is not aligned for it
// (its bug 54412), so it goes without.
#if !defined(_WIN32) || defined(__clang__)
#define BZ_X86_WIDE 1
#endif
#endif
#endif

#ifdef BZ_SIMD_PLAIN
struct Bytes {
  std::uint8_t b[16];
};
#else
using Bytes = std::uint8_t __attribute__((vector_size(16)));
#endif

template <class V = Bytes>
V get(const void* p) {
  V v;
  std::memcpy(&v, p, sizeof v);
  return v;
}

// One assignment, as g++ makes two halves of a memcpy, by way of the stack.
template <class V>
void set(void* p, V v) {
  struct [[gnu::packed, gnu::may_alias]] Loose {
    V v;
  };
  static_cast<Loose*>(p)->v = v;
}

// What was built for any processor of its kind asks once, before main, what this one
// has. Until then the answers are no: slower, and as right.
#ifdef BZ_X86
struct Cpu {
  unsigned one = 0;    // ecx of leaf 1: up to AVX
  unsigned seven = 0;  // ebx of leaf 7: AVX2, SHA and BMI
  unsigned later = 0;  // ecx of leaf 7
  bool wide = false;   // it has AVX2, and the system keeps the wide registers of a thread
};
inline Cpu ask() noexcept {
  Cpu has;
  unsigned a = 0;
  unsigned b = 0;
  unsigned d = 0;
  if (__get_cpuid(1, &a, &b, &has.one, &d) == 0) return Cpu{};
  if (__get_cpuid_count(7, 0, &a, &has.seven, &has.later, &d) == 0) return has;
  if ((has.one & bit_OSXSAVE) != 0) {
    unsigned low = 0;   // NOLINT(misc-const-correctness): the asm writes it
    unsigned high = 0;  // NOLINT(misc-const-correctness)
    asm("xgetbv" : "=a"(low), "=d"(high) : "c"(0));
    has.wide = (low & 6U) == 6U && (has.one & bit_AVX) != 0 && (has.seven & bit_AVX2) != 0;
  }
  return has;
}
inline const Cpu cpu = ask();
// has: every one of these bits is set.
constexpr bool has(unsigned in, unsigned bits) noexcept { return (in & bits) == bits; }
#endif
#ifdef BZ_ARM_ASK
inline bool has(unsigned long bits) noexcept { return (::getauxval(AT_HWCAP) & bits) == bits; }
#endif

// each is f of the bytes of a and b, one place at a time.
template <class F>
Bytes each(const std::uint8_t* a, const std::uint8_t* b, F f) {
#ifdef BZ_SIMD_PLAIN
  Bytes out;
  for (int i = 0; i < 16; i++) out.b[i] = static_cast<std::uint8_t>(f(a[i], b[i]));
  return out;
#else
  const auto out = f(get(a), get(b));
  return get(&out);
#endif
}

// yes is all the bits of a byte where x holds: vectors compare to that.
template <class T>
auto yes(T x) {
  if constexpr (std::is_same_v<T, bool>) {
    return x ? 255 : 0;
  } else {
    return x;
  }
}

inline Bytes splat(std::uint8_t x) {
  std::uint8_t b[16];
  for (std::uint8_t& c : b) c = x;
  return get(b);
}

// first is where the first byte that is not 0 is, or 16.
inline int first(const std::uint8_t* m) {
#ifdef BZ_ARM
  const uint8x16_t v = vld1q_u8(m);
  const uint8x8_t half = vshrn_n_u16(vreinterpretq_u16_u8(vtstq_u8(v, v)), 4);  // four bits a byte
  const std::uint64_t bits = vget_lane_u64(vreinterpret_u64_u8(half), 0);
  return bits == 0 ? 16 : std::countr_zero(bits) / 4;
#elif defined(BZ_X86)
  const int zero = _mm_movemask_epi8(_mm_cmpeq_epi8(get<__m128i>(m), _mm_setzero_si128()));
  return std::countr_one(static_cast<std::uint32_t>(zero));
#else
  int i = 0;
  while (i < 16 && m[i] == 0) ++i;
  return i;
#endif
}

// marks has bit 4 * i where byte i is not 0.
inline std::uint64_t marks(const std::uint8_t* m) {
#ifdef BZ_ARM
  const uint8x16_t v = vld1q_u8(m);
  const uint8x8_t half = vshrn_n_u16(vreinterpretq_u16_u8(vtstq_u8(v, v)), 4);
  return vget_lane_u64(vreinterpret_u64_u8(half), 0) & 0x1111111111111111U;
#else
  std::uint64_t out = 0;
#ifdef BZ_X86
  const int zero = _mm_movemask_epi8(_mm_cmpeq_epi8(get<__m128i>(m), _mm_setzero_si128()));
  out = ~static_cast<std::uint32_t>(zero) & 0xFFFFU;
  out = (out | (out << 24U)) & 0x000000FF000000FFU;
  out = (out | (out << 12U)) & 0x000F000F000F000FU;
  out = (out | (out << 6U)) & 0x0303030303030303U;
  return (out | (out << 3U)) & 0x1111111111111111U;
#else
  for (int i = 0; i < 16; i++) out |= static_cast<std::uint64_t>(m[i] != 0) << (4 * i);
  return out;
#endif
#endif
}

// ring marks which of the sixteen bytes at m are x, with byte `first` lowest and
// round from there; mark_place is the place of the lowest mark. Each processor has
// its own distance between two marks.
inline std::uint64_t ring(const std::uint8_t* m, std::uint8_t x, std::size_t first,
                          std::size_t most) {
#ifdef BZ_X86
  const __m128i same = _mm_cmpeq_epi8(get<__m128i>(m), _mm_set1_epi8(static_cast<char>(x)));
  const auto bits = static_cast<std::uint32_t>(_mm_movemask_epi8(same));
  return ((bits | (bits << 16U)) >> first) & ((1U << most) - 1);
#else
#ifdef BZ_ARM
  const uint8x16_t same = vceqq_u8(vld1q_u8(m), vdupq_n_u8(x));
  const uint8x8_t half = vshrn_n_u16(vreinterpretq_u16_u8(same), 4);
  const std::uint64_t bits = vget_lane_u64(vreinterpret_u64_u8(half), 0) & 0x1111111111111111U;
#else
  std::uint64_t bits = 0;
  for (std::size_t i = 0; i < 16; i++) bits |= static_cast<std::uint64_t>(m[i] == x) << (4 * i);
#endif
  return std::rotr(bits, static_cast<int>(4 * first)) & (~std::uint64_t{0} >> (64 - (4 * most)));
#endif
}

inline std::size_t mark_place(std::uint64_t marks) {
#ifdef BZ_X86
  return static_cast<std::size_t>(trailing_zeros(marks));
#else
  return static_cast<std::size_t>(trailing_zeros(marks)) / 4;
#endif
}

#ifdef BZ_X86
#ifdef __SSSE3__
inline constexpr bool shuffles = true;
#else
inline const bool shuffles = has(cpu.one, bit_SSSE3);
#endif
#endif

// lookup is table[at[i]] in each place, and 0 where at[i] is 16 or more.
inline Bytes lookup(const std::uint8_t* table, const std::uint8_t* at) {
#ifdef BZ_ARM
  const uint8x16_t out = vqtbl1q_u8(vld1q_u8(table), vld1q_u8(at));
  return get(&out);
#else
#ifdef BZ_X86
  // Every x86-64 since 2011 has pshufb, but not every one there is. It is asked for
  // here, in line, as a function compiled for it could not be inlined: this is in the
  // inner loop of std.compress.flate, which is 1.8 times as fast for it.
  if (shuffles) {
    // It gives 0 where the top bit is set, which this sets from 16 on.
    const __m128i i = _mm_adds_epu8(get<__m128i>(at), _mm_set1_epi8(0x70));
    auto out = get<__m128i>(table);
#ifdef __SSSE3__
    out = _mm_shuffle_epi8(out, i);
#else
    asm("pshufb %1, %0" : "+x"(out) : "x"(i));
#endif
    return get(&out);
  }
#endif
  std::uint8_t out[16];
  for (int i = 0; i < 16; i++) out[i] = at[i] < 16 ? table[at[i]] : 0;
  return get(out);
#endif
}

inline void put(std::uint8_t* to, const std::uint8_t* x) { std::memcpy(to, x, 16); }

// repeat is the first n of the 16 bytes of x, over and over. repeat_or has a
// row more, which takes the four bytes of a number instead.
struct Rounds {
  std::uint8_t at[18][16];
};
constexpr Rounds rounds() {
  Rounds r{};
  for (int n = 1; n <= 17; n++) {
    for (int i = 0; i < 16; i++)
      r.at[n][i] = static_cast<std::uint8_t>(n == 17 ? 16 + (i % 4) : i % n);
  }
  return r;
}
inline constexpr Rounds round_table = rounds();
inline Bytes repeat(const std::uint8_t* x, std::size_t n) { return lookup(x, round_table.at[n]); }

inline Bytes repeat_or(const std::uint8_t* x, std::size_t n, std::uint32_t other) {
#ifdef BZ_ARM
  const uint8x16x2_t both = {{vld1q_u8(x), vreinterpretq_u8_u32(vdupq_n_u32(other))}};
  const uint8x16_t out = vqtbl2q_u8(both, vld1q_u8(round_table.at[n]));
  return get(&out);
#else
  std::uint32_t w[4];
  const Bytes turned = repeat(x, n == 17 ? 16 : n);
  std::memcpy(w, &turned, sizeof w);
  const std::uint32_t all = n == 17 ? ~0U : 0U;
  for (std::uint32_t& v : w) v = (v & ~all) | (other & all);
  return get(w);
#endif
}

// The CRC-32 of zip and PNG, eight bytes at a time: by the instruction ARM
// has for it, by multiplying on x86, or by eight tables, of which table k is for a byte with k more
// after it.
struct CrcTables {
  std::uint32_t t[8][256];
};
constexpr CrcTables crc_tables() {
  CrcTables c{};
  for (std::uint32_t i = 0; i < 256; i++) {
    std::uint32_t x = i;
    for (int k = 0; k < 8; k++) x = (x >> 1U) ^ ((x & 1U) != 0 ? 0xEDB88320U : 0U);
    c.t[0][i] = x;
  }
  for (std::uint32_t i = 0; i < 256; i++) {
    for (int k = 1; k < 8; k++) {
      const std::uint32_t x = c.t[k - 1][i];
      c.t[k][i] = c.t[0][x & 255U] ^ (x >> 8U);
    }
  }
  return c;
}
inline constexpr CrcTables crc_table = crc_tables();

inline std::uint32_t crc_byte(std::uint32_t c, std::uint8_t x) {
  return crc_table.t[0][(c ^ x) & 255U] ^ (c >> 8U);
}

#ifdef BZ_ARM_ASK
inline const bool crc_fast = has(HWCAP_CRC32);
#endif

// The first byte of the eight is the lowest of x.
inline std::uint32_t crc_eight(std::uint32_t c, std::uint64_t x) {
#if !defined(BZ_SIMD_PLAIN) && defined(__ARM_FEATURE_CRC32)
  return __crc32d(c, x);
#else
#ifdef BZ_ARM_ASK
  if (crc_fast) {
    std::uint32_t out = 0;
    asm(".arch_extension crc\n\tcrc32x %w0, %w1, %x2" : "=r"(out) : "r"(c), "r"(x));
    return out;
  }
#endif
  x ^= c;
  c = 0;
  for (int k = 7; k >= 0; k--) {
    c ^= crc_table.t[k][x & 255U];
    x >>= 8U;
  }
  return c;
#endif
}

#ifdef BZ_X86
// x86 has no instruction for this CRC (its crc32 is of another polynomial),
// but one that multiplies without carries. Four lanes of 16 bytes are each
// moved 64 bytes on by a multiplication, then made one, then 32 bits:
// Gopal and others, "Fast CRC Computation for Generic Polynomials Using
// PCLMULQDQ Instruction", Intel, 2009, whose constants these are.
#define BZ_CLMUL __attribute__((target("pclmul,sse4.1")))
inline const bool clmul_fast = has(cpu.one, bit_PCLMUL | bit_SSE4_1);
struct Clmul {
  BZ_CLMUL static __m128i on(__m128i x, __m128i k, __m128i y) noexcept {
    return _mm_xor_si128(
        _mm_xor_si128(_mm_clmulepi64_si128(x, k, 0x00), _mm_clmulepi64_si128(x, k, 0x11)), y);
  }
  // end takes in the sixteens that are left, and makes 32 bits of the 16 bytes.
  BZ_CLMUL static std::uint32_t end(__m128i x, const std::uint8_t* p, std::size_t n) noexcept {
    const __m128i by16 = _mm_set_epi64x(0x00ccaa009e, 0x01751997d0);
    const __m128i low = _mm_setr_epi32(-1, 0, -1, 0);
    for (std::size_t i = 0; i < n; i += 16) x = on(x, by16, get<__m128i>(p + i));
    x = _mm_xor_si128(_mm_srli_si128(x, 8), _mm_clmulepi64_si128(x, by16, 0x10));
    x = _mm_xor_si128(
        _mm_srli_si128(x, 4),
        _mm_clmulepi64_si128(_mm_and_si128(x, low), _mm_set_epi64x(0, 0x0163cd6124), 0));
    const __m128i poly = _mm_set_epi64x(0x01f7011641, 0x01db710641);
    const __m128i q = _mm_and_si128(_mm_clmulepi64_si128(_mm_and_si128(x, low), poly, 0x10), low);
    x = _mm_xor_si128(x, _mm_clmulepi64_si128(q, poly, 0x00));
    return static_cast<std::uint32_t>(_mm_extract_epi32(x, 1));
  }
};

BZ_CLMUL inline std::uint32_t crc_clmul(std::uint32_t c, const std::uint8_t* p, std::size_t n) {
  const __m128i by64 = _mm_set_epi64x(0x01c6e41596, 0x0154442bd4);
  __m128i x[4];
  for (std::size_t j = 0; j < 4; j++) x[j] = get<__m128i>(p + (16 * j));
  x[0] = _mm_xor_si128(x[0], _mm_cvtsi32_si128(static_cast<int>(c)));
  std::size_t i = 64;
  for (; n - i >= 64; i += 64) {
    for (std::size_t j = 0; j < 4; j++)
      x[j] = Clmul::on(x[j], by64, get<__m128i>(p + i + (16 * j)));
  }
  const __m128i by16 = _mm_set_epi64x(0x00ccaa009e, 0x01751997d0);
  for (std::size_t j = 1; j < 4; j++) x[0] = Clmul::on(x[0], by16, x[j]);
  return Clmul::end(x[0], p + i, n - i);
}

// The same with eight lanes of 32 bytes, for 256 bytes at least.
#ifdef BZ_X86_WIDE
#define BZ_CLMUL_WIDE __attribute__((target("avx2,pclmul,vpclmulqdq")))
inline const bool clmul_wide = clmul_fast && cpu.wide && has(cpu.later, bit_VPCLMULQDQ);

struct ClmulWide {
  using V = __m256i;
  BZ_CLMUL_WIDE __attribute__((always_inline)) static V at(const std::uint8_t* q) noexcept {
    return _mm256_loadu_si256(reinterpret_cast<const V*>(q));
  }
  BZ_CLMUL_WIDE __attribute__((always_inline)) static V on(V x, V k, V y) noexcept {
    return _mm256_xor_si256(_mm256_xor_si256(_mm256_clmulepi64_epi128(x, k, 0x00),
                                             _mm256_clmulepi64_epi128(x, k, 0x11)),
                            y);
  }
};

BZ_CLMUL_WIDE inline std::uint32_t crc_wide(std::uint32_t c, const std::uint8_t* p, std::size_t n) {
  using V = ClmulWide::V;
  const V by256 = _mm256_broadcastsi128_si256(_mm_set_epi64x(0x01322d1430, 0x011542778a));
  const V by32 = _mm256_broadcastsi128_si256(_mm_set_epi64x(0x015a546366, 0x00f1da05aa));
  V x[8];
  for (std::size_t j = 0; j < 8; j++) x[j] = ClmulWide::at(p + (32 * j));
  x[0] = _mm256_xor_si256(x[0], _mm256_zextsi128_si256(_mm_cvtsi32_si128(static_cast<int>(c))));
  std::size_t i = 256;
  for (; n - i >= 256; i += 256) {
    for (std::size_t j = 0; j < 8; j++)
      x[j] = ClmulWide::on(x[j], by256, ClmulWide::at(p + i + (32 * j)));
  }
  for (std::size_t j = 1; j < 8; j++) x[0] = ClmulWide::on(x[0], by32, x[j]);
  for (; n - i >= 32; i += 32) x[0] = ClmulWide::on(x[0], by32, ClmulWide::at(p + i));
  const __m128i by16 = _mm_set_epi64x(0x00ccaa009e, 0x01751997d0);
  const __m128i lo = _mm256_castsi256_si128(x[0]);
  const __m128i hi = _mm256_extracti128_si256(x[0], 1);
  return Clmul::end(Clmul::on(lo, by16, hi), p + i, n - i);
}
#endif
#endif

// n is 64 at least, and sixteens.
inline std::uint32_t crc_many(std::uint32_t c, const std::uint8_t* p, std::size_t n) {
#ifdef BZ_X86
#ifdef BZ_X86_WIDE
  if (clmul_wide && n >= 256) return crc_wide(c, p, n);
#endif
  if (clmul_fast) return crc_clmul(c, p, n);
#endif
  for (std::size_t i = 0; i < n; i += 8) {
    std::uint64_t x = 0;
    std::memcpy(&x, p + i, sizeof x);
    c = crc_eight(c, x);
  }
  return c;
}

// The steps of SHA-256, on four words. sha_fast: the processor has them.
struct Words {
  std::uint32_t w[4];
};
#if defined(BZ_ARM) && defined(__ARM_FEATURE_SHA2)
#define BZ_SHA 1
inline constexpr bool sha_fast = true;
#elif defined(BZ_ARM_ASK)
inline const bool sha_fast = has(HWCAP_SHA2);
#else
inline constexpr bool sha_fast = false;
#endif

inline Words words(const std::uint8_t* p) {
  Words out;
#ifdef BZ_ARM
  vst1q_u32(out.w, vreinterpretq_u32_u8(vrev32q_u8(vld1q_u8(p))));
#else
  for (std::size_t i = 0; i < 4; i++) {
    const std::uint8_t* q = p + (4 * i);
    out.w[i] = (std::uint32_t{q[0]} << 24U) | (std::uint32_t{q[1]} << 16U) |
               (std::uint32_t{q[2]} << 8U) | q[3];
  }
#endif
  return out;
}

inline Words add(const std::uint32_t* a, const std::uint32_t* b) {
  Words out;
#ifdef BZ_SIMD_PLAIN
  for (int i = 0; i < 4; i++) out.w[i] = a[i] + b[i];
#else
  using V = std::uint32_t __attribute__((vector_size(16)));
  const V v = get<V>(a) + get<V>(b);
  std::memcpy(out.w, &v, sizeof out.w);
#endif
  return out;
}

inline std::uint32_t ror(std::uint32_t x, int n) { return std::rotr(x, n); }

// The steps without the processor's help. They are apart from the steps
// themselves so that those stay small: called and not inlined, a step gives
// its words back in two registers of 64 bits, and the next one waits for them.
template <bool high>
Words sha_rounds_plain(const std::uint32_t* a, const std::uint32_t* e, const std::uint32_t* w) {
  Words out;
  std::uint32_t s[8] = {a[0], a[1], a[2], a[3], e[0], e[1], e[2], e[3]};
  for (int i = 0; i < 4; i++) {
    const std::uint32_t t = s[7] + w[i] + ((s[4] & s[5]) ^ (~s[4] & s[6])) +
                            (ror(s[4], 6) ^ ror(s[4], 11) ^ ror(s[4], 25));
    const std::uint32_t u = ((s[0] & s[1]) ^ (s[0] & s[2]) ^ (s[1] & s[2])) +
                            (ror(s[0], 2) ^ ror(s[0], 13) ^ ror(s[0], 22));
    std::memmove(s + 1, s, 7 * sizeof s[0]);
    s[4] += t;
    s[0] = t + u;
  }
  std::memcpy(out.w, high ? s : s + 4, sizeof out.w);
  return out;
}
inline Words sha_spread_plain(const std::uint32_t* a, const std::uint32_t* b,
                              const std::uint32_t* c, const std::uint32_t* d) {
  Words out;
  std::uint32_t m[20];
  const std::uint32_t* const from[] = {a, b, c, d};
  for (std::size_t i = 0; i < 4; i++) std::memcpy(m + (4 * i), from[i], sizeof out.w);
  for (int i = 16; i < 20; i++) {
    const std::uint32_t x = m[i - 15];
    const std::uint32_t y = m[i - 2];
    m[i] = m[i - 16] + m[i - 7] + (ror(x, 7) ^ ror(x, 18) ^ (x >> 3U)) +
           (ror(y, 17) ^ ror(y, 19) ^ (y >> 10U));
  }
  std::memcpy(out.w, m + 16, sizeof out.w);
  return out;
}

// sha_rounds does four rounds on the state a (words a to d) and e (e to h);
// w holds the message words with the round constants added. It gives the
// new a, or the new e.
template <bool high>
[[gnu::always_inline]] inline Words sha_rounds(const std::uint32_t* a, const std::uint32_t* e,
                                               const std::uint32_t* w) {
  Words out;
#ifdef BZ_SHA
  const uint32x4_t x = vld1q_u32(a);
  const uint32x4_t y = vld1q_u32(e);
  const uint32x4_t m = vld1q_u32(w);
  vst1q_u32(out.w, high ? vsha256hq_u32(x, y, m) : vsha256h2q_u32(y, x, m));
#else
#ifdef BZ_ARM_ASK
  if (sha_fast) {
    uint32x4_t x = vld1q_u32(high ? a : e);
    const uint32x4_t y = vld1q_u32(high ? e : a);
    const uint32x4_t m = vld1q_u32(w);
    if constexpr (high) {
      asm(".arch_extension sha2\n\tsha256h %q0, %q1, %2.4s" : "+w"(x) : "w"(y), "w"(m));
    } else {
      asm(".arch_extension sha2\n\tsha256h2 %q0, %q1, %2.4s" : "+w"(x) : "w"(y), "w"(m));
    }
    vst1q_u32(out.w, x);
    return out;
  }
#endif
  out = sha_rounds_plain<high>(a, e, w);
#endif
  return out;
}

// sha_spread is the next four message words after a, b, c and d.
[[gnu::always_inline]] inline Words sha_spread(const std::uint32_t* a, const std::uint32_t* b,
                                               const std::uint32_t* c, const std::uint32_t* d) {
  Words out;
#ifdef BZ_SHA
  vst1q_u32(out.w, vsha256su1q_u32(vsha256su0q_u32(vld1q_u32(a), vld1q_u32(b)), vld1q_u32(c),
                                   vld1q_u32(d)));
#else
#ifdef BZ_ARM_ASK
  if (sha_fast) {
    uint32x4_t x = vld1q_u32(a);
    asm(".arch_extension sha2\n\tsha256su0 %0.4s, %1.4s\n\tsha256su1 %0.4s, %2.4s, %3.4s"
        : "+&w"(x)
        : "w"(vld1q_u32(b)), "w"(vld1q_u32(c)), "w"(vld1q_u32(d)));
    vst1q_u32(out.w, x);
    return out;
  }
#endif
  out = sha_spread_plain(a, b, c, d);
#endif
  return out;
}

// Whole blocks of SHA-1, SHA-256 and SHA-512 by the processor. Each gives false,
// having done nothing, where it cannot; k is the table of round constants.
#ifdef BZ_X86
#define BZ_SHA_X86 __attribute__((target("sha,sse4.1,ssse3")))
inline const bool blocks_fast = has(cpu.one, bit_SSSE3 | bit_SSE4_1) && has(cpu.seven, bit_SHA);

BZ_SHA_X86 inline void sha256_fast(std::uint32_t* h, const void* k, const std::uint8_t* p,
                                   std::size_t n) {
  const __m128i turn = _mm_set_epi64x(0x0c0d0e0f08090a0b, 0x0405060700010203);
  const auto* const ks = static_cast<const std::uint8_t*>(k);
  // The instructions take the state as a, b, e, f and c, d, g, h.
  const __m128i cdab = _mm_shuffle_epi32(get<__m128i>(h), 0xB1);
  const __m128i efgh = _mm_shuffle_epi32(get<__m128i>(h + 4), 0x1B);
  __m128i abef = _mm_alignr_epi8(cdab, efgh, 8);
  __m128i cdgh = _mm_blend_epi16(efgh, cdab, 0xF0);
  for (std::size_t at = 0; at + 64 <= n; at += 64) {
    const __m128i abef0 = abef;
    const __m128i cdgh0 = cdgh;
    __m128i m[4];
    for (std::size_t i = 0; i < 4; i++)
      m[i] = _mm_shuffle_epi8(get<__m128i>(p + at + (16 * i)), turn);
#pragma GCC unroll 16
    for (std::size_t i = 0; i < 16; i++) {
      const __m128i w = _mm_add_epi32(m[i % 4], get<__m128i>(ks + (16 * i)));
      cdgh = _mm_sha256rnds2_epu32(cdgh, abef, w);
      abef = _mm_sha256rnds2_epu32(abef, cdgh, _mm_shuffle_epi32(w, 0x0E));
      if (i < 12) {
        const __m128i last = m[(i + 3) % 4];
        const __m128i some = _mm_add_epi32(_mm_sha256msg1_epu32(m[i % 4], m[(i + 1) % 4]),
                                           _mm_alignr_epi8(last, m[(i + 2) % 4], 4));
        m[i % 4] = _mm_sha256msg2_epu32(some, last);
      }
    }
    abef = _mm_add_epi32(abef, abef0);
    cdgh = _mm_add_epi32(cdgh, cdgh0);
  }
  const __m128i feba = _mm_shuffle_epi32(abef, 0x1B);
  const __m128i dchg = _mm_shuffle_epi32(cdgh, 0xB1);
  set(h, _mm_blend_epi16(feba, dchg, 0xF0));
  set(h + 4, _mm_alignr_epi8(dchg, feba, 8));
}

// Five times four rounds of SHA-1, all of one kind, from the first-th four.
template <int kind>
BZ_SHA_X86 inline void sha1_five(__m128i& abcd, __m128i& e, __m128i (&m)[4]) {
#pragma GCC unroll 5
  for (int j = 0; j < 5; j++) {
    const int i = (5 * kind) + j;
    if (i >= 4) {
      const __m128i some =
          _mm_xor_si128(_mm_sha1msg1_epu32(m[i % 4], m[(i + 1) % 4]), m[(i + 2) % 4]);
      m[i % 4] = _mm_sha1msg2_epu32(some, m[(i + 3) % 4]);
    }
    e = i == 0 ? _mm_add_epi32(e, m[0]) : _mm_sha1nexte_epu32(e, m[i % 4]);
    const __m128i was = abcd;
    abcd = _mm_sha1rnds4_epu32(abcd, e, kind);
    e = was;
  }
}
BZ_SHA_X86 inline void sha1_fast(std::uint32_t* h, const std::uint8_t* p, std::size_t n) {
  const __m128i turn = _mm_set_epi64x(0x0001020304050607, 0x08090a0b0c0d0e0f);
  __m128i abcd = _mm_shuffle_epi32(get<__m128i>(h), 0x1B);
  __m128i e = _mm_set_epi32(static_cast<int>(h[4]), 0, 0, 0);
  for (std::size_t at = 0; at + 64 <= n; at += 64) {
    const __m128i abcd0 = abcd;
    const __m128i e0 = e;
    __m128i m[4];
    for (std::size_t i = 0; i < 4; i++)
      m[i] = _mm_shuffle_epi8(get<__m128i>(p + at + (16 * i)), turn);
    sha1_five<0>(abcd, e, m);
    sha1_five<1>(abcd, e, m);
    sha1_five<2>(abcd, e, m);
    sha1_five<3>(abcd, e, m);
    e = _mm_sha1nexte_epu32(e, e0);
    abcd = _mm_add_epi32(abcd, abcd0);
  }
  set(h, _mm_shuffle_epi32(abcd, 0x1B));
  h[4] = static_cast<std::uint32_t>(_mm_extract_epi32(e, 3));
}
#elif defined(BZ_SHA) || defined(BZ_ARM_ASK)
#ifdef BZ_SHA
#define BZ_SHA_ARM
inline constexpr bool blocks_fast = true;
#else
#define BZ_SHA_ARM __attribute__((target("+sha2")))
inline const bool blocks_fast = has(HWCAP_SHA1);
#endif
BZ_SHA_ARM inline void sha1_fast(std::uint32_t* h, const std::uint8_t* p, std::size_t n) {
  constexpr std::uint32_t k[4] = {0x5A827999, 0x6ED9EBA1, 0x8F1BBCDC, 0xCA62C1D6};
  uint32x4_t abcd = vld1q_u32(h);
  std::uint32_t e = h[4];
  for (std::size_t at = 0; at + 64 <= n; at += 64) {
    const uint32x4_t abcd0 = abcd;
    const std::uint32_t e0 = e;
    uint32x4_t m[4];
    for (std::size_t i = 0; i < 4; i++)
      m[i] = vreinterpretq_u32_u8(vrev32q_u8(vld1q_u8(p + at + (16 * i))));
#pragma GCC unroll 20
    for (std::size_t i = 0; i < 20; i++) {
      if (i >= 4) {
        const uint32x4_t some = vsha1su0q_u32(m[i % 4], m[(i + 1) % 4], m[(i + 2) % 4]);
        m[i % 4] = vsha1su1q_u32(some, m[(i + 3) % 4]);
      }
      const uint32x4_t w = vaddq_u32(m[i % 4], vdupq_n_u32(k[i / 5]));
      const std::uint32_t next = vsha1h_u32(vgetq_lane_u32(abcd, 0));
      if (i < 5) {
        abcd = vsha1cq_u32(abcd, e, w);
      } else if (i >= 10 && i < 15) {
        abcd = vsha1mq_u32(abcd, e, w);
      } else {
        abcd = vsha1pq_u32(abcd, e, w);
      }
      e = next;
    }
    abcd = vaddq_u32(abcd, abcd0);
    e += e0;
  }
  vst1q_u32(h, abcd);
  h[4] = e;
}
#endif

#if defined(BZ_ARM) && defined(__ARM_FEATURE_SHA512)
#define BZ_SHA512
inline constexpr bool sha512_has = true;
#elif defined(BZ_ARM_ASK) && defined(HWCAP_SHA512)
#define BZ_SHA512 __attribute__((target("arch=armv8.2-a+sha3")))
inline const bool sha512_has = has(HWCAP_SHA512);
#endif
#ifdef BZ_SHA512
BZ_SHA512 inline void sha512_fast(std::uint64_t* h, const std::uint64_t* k, const std::uint8_t* p,
                                  std::size_t n) {
  uint64x2_t ab = vld1q_u64(h);
  uint64x2_t cd = vld1q_u64(h + 2);
  uint64x2_t ef = vld1q_u64(h + 4);
  uint64x2_t gh = vld1q_u64(h + 6);
  for (std::size_t at = 0; at + 128 <= n; at += 128) {
    const uint64x2_t was[4] = {ab, cd, ef, gh};
    uint64x2_t m[8];
    for (std::size_t i = 0; i < 8; i++)
      m[i] = vreinterpretq_u64_u8(vrev64q_u8(vld1q_u8(p + at + (16 * i))));
#pragma GCC unroll 40
    for (std::size_t i = 0; i < 40; i++) {
      if (i >= 8) {
        m[i % 8] = vsha512su1q_u64(vsha512su0q_u64(m[i % 8], m[(i + 1) % 8]), m[(i + 7) % 8],
                                   vextq_u64(m[(i + 4) % 8], m[(i + 5) % 8], 1));
      }
      const uint64x2_t w = vaddq_u64(m[i % 8], vld1q_u64(k + (2 * i)));
      const uint64x2_t t = vsha512hq_u64(vaddq_u64(vextq_u64(w, w, 1), gh), vextq_u64(ef, gh, 1),
                                         vextq_u64(cd, ef, 1));
      const uint64x2_t top = vsha512h2q_u64(t, cd, ab);
      gh = ef;
      ef = vaddq_u64(cd, t);
      cd = ab;
      ab = top;
    }
    ab = vaddq_u64(ab, was[0]);
    cd = vaddq_u64(cd, was[1]);
    ef = vaddq_u64(ef, was[2]);
    gh = vaddq_u64(gh, was[3]);
  }
  vst1q_u64(h, ab);
  vst1q_u64(h + 2, cd);
  vst1q_u64(h + 4, ef);
  vst1q_u64(h + 6, gh);
}
#endif

inline bool sha1_blocks([[maybe_unused]] std::uint32_t* h, [[maybe_unused]] const std::uint8_t* p,
                        [[maybe_unused]] std::size_t n) {
#if defined(BZ_X86) || defined(BZ_SHA_ARM)
  if (blocks_fast) {
    sha1_fast(h, p, n);
    return true;
  }
#endif
  return false;
}
inline bool sha256_blocks([[maybe_unused]] std::uint32_t* h, [[maybe_unused]] const void* k,
                          [[maybe_unused]] const std::uint8_t* p, [[maybe_unused]] std::size_t n) {
#ifdef BZ_X86
  if (blocks_fast) {
    sha256_fast(h, k, p, n);
    return true;
  }
#endif
  return false;
}
// SHA-512 has no instructions of its own on most x86 processors. The words of two
// blocks are made side by side in wide registers, during the rounds of the first;
// the second is only rounds. The rounds are written out, each with the names one
// place on, so nothing is moved between them.
#ifdef BZ_X86_WIDE
#define BZ_SHA512_X86 __attribute__((target("avx2,bmi,bmi2")))
inline const bool sha512_wide_has = cpu.wide && has(cpu.seven, bit_BMI | bit_BMI2);

struct Sha512 {
  using V = __m256i;
  using W = std::uint64_t;

  W w[2][80];
  const W* k;

  template <unsigned N>
  BZ_SHA512_X86 static W turn(W x) noexcept {
    return (x >> N) | (x << (64U - N));
  }
  BZ_SHA512_X86 __attribute__((always_inline)) void put(std::size_t t, V x) noexcept {
    const auto c = get<__m128i>(k + (2 * t));
    const V s = _mm256_add_epi64(x, _mm256_broadcastsi128_si256(c));
    set(w[0] + (2 * t), _mm256_castsi256_si128(s));
    set(w[1] + (2 * t), _mm256_extracti128_si256(s, 1));
  }
  // step makes the words 2t and 2t + 1 of both blocks, in place of those 16 before.
  BZ_SHA512_X86 __attribute__((always_inline)) void step(std::size_t t, V& x0, V x1, V x4, V x5,
                                                         V x7) noexcept {
    const V by8 = _mm256_setr_epi8(1, 2, 3, 4, 5, 6, 7, 0, 9, 10, 11, 12, 13, 14, 15, 8, 1, 2, 3, 4,
                                   5, 6, 7, 0, 9, 10, 11, 12, 13, 14, 15, 8);
    const V a = _mm256_alignr_epi8(x1, x0, 8);
    const V b = _mm256_alignr_epi8(x5, x4, 8);
    const V a1 = _mm256_or_si256(_mm256_srli_epi64(a, 1), _mm256_slli_epi64(a, 63));
    const V s0 = _mm256_xor_si256(_mm256_xor_si256(a1, _mm256_shuffle_epi8(a, by8)),
                                  _mm256_srli_epi64(a, 7));
    const V y1 = _mm256_xor_si256(_mm256_srli_epi64(x7, 19), _mm256_slli_epi64(x7, 45));
    const V y2 = _mm256_xor_si256(_mm256_srli_epi64(x7, 61), _mm256_slli_epi64(x7, 3));
    const V s1 = _mm256_xor_si256(_mm256_xor_si256(y1, y2), _mm256_srli_epi64(x7, 6));
    x0 = _mm256_add_epi64(_mm256_add_epi64(_mm256_add_epi64(x0, s0), b), s1);
    put(t, x0);
  }
  // round is one, of which `bc` is b ^ c, and becomes a ^ b.
  BZ_SHA512_X86 __attribute__((always_inline)) static void round(W a, W b, W& d, W e, W f, W g,
                                                                 W& h, W& bc, W x) noexcept {
    h += x + (~e & g) + (e & f) + (turn<14>(e) ^ turn<18>(e) ^ turn<41>(e));
    d += h;
    const W ab = a ^ b;
    h += ((bc & ab) ^ b) + (turn<28>(a) ^ turn<34>(a) ^ turn<39>(a));
    bc = ab;
  }
  BZ_SHA512_X86 __attribute__((always_inline)) static void two(W& a, W& b, W& c, W& d, W& e, W& f,
                                                               W& g, W& h, W& bc,
                                                               const W* x) noexcept {
    round(a, b, d, e, f, g, h, bc, x[0]);
    round(h, a, c, d, e, f, g, bc, x[1]);
  }
};

// both does the block at p, and the one at q after it unless that is the same.
BZ_SHA512_X86 inline void sha512_both(std::uint64_t* h, const std::uint64_t* k,
                                      const std::uint8_t* p, const std::uint8_t* q) noexcept {
  using V = Sha512::V;
  Sha512 s;
  s.k = k;
  const V swap = _mm256_setr_epi8(7, 6, 5, 4, 3, 2, 1, 0, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4,
                                  3, 2, 1, 0, 15, 14, 13, 12, 11, 10, 9, 8);
  V m[8];
  for (std::size_t i = 0; i < 8; i++) {
    const auto one = get<__m128i>(p + (16 * i));
    const auto two = get<__m128i>(q + (16 * i));
    m[i] = _mm256_shuffle_epi8(_mm256_inserti128_si256(_mm256_castsi128_si256(one), two, 1), swap);
    s.put(i, m[i]);
  }
  auto [m0, m1, m2, m3, m4, m5, m6, m7] = m;
  std::uint64_t v[8];
  std::memcpy(v, h, sizeof v);
  auto& [a, b, c, d, e, f, g, last] = v;
  std::uint64_t bc = b ^ c;
  const std::uint64_t* x = s.w[0];
  Sha512::two(a, b, c, d, e, f, g, last, bc, x + 0);
  Sha512::two(g, last, a, b, c, d, e, f, bc, x + 2);
  Sha512::two(e, f, g, last, a, b, c, d, bc, x + 4);
  Sha512::two(c, d, e, f, g, last, a, b, bc, x + 6);
  Sha512::two(a, b, c, d, e, f, g, last, bc, x + 8);
  Sha512::two(g, last, a, b, c, d, e, f, bc, x + 10);
  Sha512::two(e, f, g, last, a, b, c, d, bc, x + 12);
  Sha512::two(c, d, e, f, g, last, a, b, bc, x + 14);
  for (std::size_t t = 8; t < 40; t += 8) {
    x += 16;
    s.step(t + 0, m0, m1, m4, m5, m7);
    Sha512::two(a, b, c, d, e, f, g, last, bc, x + 0);
    s.step(t + 1, m1, m2, m5, m6, m0);
    Sha512::two(g, last, a, b, c, d, e, f, bc, x + 2);
    s.step(t + 2, m2, m3, m6, m7, m1);
    Sha512::two(e, f, g, last, a, b, c, d, bc, x + 4);
    s.step(t + 3, m3, m4, m7, m0, m2);
    Sha512::two(c, d, e, f, g, last, a, b, bc, x + 6);
    s.step(t + 4, m4, m5, m0, m1, m3);
    Sha512::two(a, b, c, d, e, f, g, last, bc, x + 8);
    s.step(t + 5, m5, m6, m1, m2, m4);
    Sha512::two(g, last, a, b, c, d, e, f, bc, x + 10);
    s.step(t + 6, m6, m7, m2, m3, m5);
    Sha512::two(e, f, g, last, a, b, c, d, bc, x + 12);
    s.step(t + 7, m7, m0, m3, m4, m6);
    Sha512::two(c, d, e, f, g, last, a, b, bc, x + 14);
  }
  for (int i = 0; i < 8; i++) h[i] = v[i] += h[i];
  if (p == q) return;
  bc = b ^ c;
  x = s.w[1];
  for (int t = 0; t < 40; t += 4, x += 8) {
    Sha512::two(a, b, c, d, e, f, g, last, bc, x);
    Sha512::two(g, last, a, b, c, d, e, f, bc, x + 2);
    Sha512::two(e, f, g, last, a, b, c, d, bc, x + 4);
    Sha512::two(c, d, e, f, g, last, a, b, bc, x + 6);
  }
  for (int i = 0; i < 8; i++) h[i] += v[i];
}
#endif

inline bool sha512_blocks([[maybe_unused]] std::uint64_t* h,
                          [[maybe_unused]] const std::uint64_t* k,
                          [[maybe_unused]] const std::uint8_t* p, [[maybe_unused]] std::size_t n) {
#ifdef BZ_SHA512
  if (sha512_has) {
    sha512_fast(h, k, p, n);
    return true;
  }
#endif
#ifdef BZ_X86_WIDE
  if (sha512_wide_has) {
    for (std::size_t i = 0; i < n; i += 256) {
      sha512_both(h, k, p + i, n - i >= 256 ? p + i + 128 : p + i);
    }
    return true;
  }
#endif
  return false;
}

// MD5 is one long chain, where each round waits for the last. So what does not
// depend on it is added first, and the one of its two halves that does comes last;
// `kept` is what keeps a compiler from finding a shorter but longer-waiting form.
// An M4 is faster with that one, so this is for x86 only.
#ifdef BZ_X86
struct Md5 {
  using W = std::uint32_t;

  static W kept(W x) noexcept {
    asm("" : "+r"(x));
    return x;
  }
  static W turn(W x, unsigned by) noexcept { return (x << by) | (x >> (32U - by)); }

  template <int Kind>
  static void round(W& a, W b, W c, W d, W add, unsigned by) noexcept {
    a += add;
    if constexpr (Kind == 0) {
      a += d ^ (b & kept(c ^ d));
    } else if constexpr (Kind == 1) {
      a = kept(a + (~d & c));
      a += b & d;
    } else if constexpr (Kind == 2) {
      a += b ^ kept(c ^ d);
    } else {
      a += c ^ (b | ~d);
    }
    a = turn(a, by) + b;
  }

  // sixteen rounds, which take the words `step` apart from `first` on.
  template <int Kind, int First, int Step, unsigned R0, unsigned R1, unsigned R2, unsigned R3>
  static void sixteen(W (&v)[4], const W* sines, const W* w) noexcept {
    auto& [a, b, c, d] = v;
    for (int i = 0; i < 16; i += 4) {
      const auto add = [&](int j) { return sines[i + j] + w[(First + (Step * (i + j))) % 16]; };
      round<Kind>(a, b, c, d, add(0), R0);
      round<Kind>(d, a, b, c, add(1), R1);
      round<Kind>(c, d, a, b, add(2), R2);
      round<Kind>(b, c, d, a, add(3), R3);
    }
  }
};

#endif

// md5_blocks mixes n bytes, of whole blocks, or does nothing and says so.
inline bool md5_blocks([[maybe_unused]] std::uint32_t* h,
                       [[maybe_unused]] const std::uint32_t* sines,
                       [[maybe_unused]] const std::uint8_t* p,
                       [[maybe_unused]] std::size_t n) noexcept {
#ifdef BZ_X86
  std::uint32_t v[4];
  std::memcpy(v, h, sizeof v);
  for (std::size_t i = 0; i < n; i += 64) {
    std::uint32_t w[16];
    std::memcpy(w, p + i, sizeof w);
    const std::uint32_t was[4] = {v[0], v[1], v[2], v[3]};
    Md5::sixteen<0, 0, 1, 7, 12, 17, 22>(v, sines, w);
    Md5::sixteen<1, 1, 5, 5, 9, 14, 20>(v, sines + 16, w);
    Md5::sixteen<2, 5, 3, 4, 11, 16, 23>(v, sines + 32, w);
    Md5::sixteen<3, 0, 7, 6, 10, 15, 21>(v, sines + 48, w);
    for (std::size_t j = 0; j < 4; j++) v[j] += was[j];
  }
  std::memcpy(h, v, sizeof v);
  return true;
#else
  return false;
#endif
}

// The decoders of hex and base64: each turns digits, some at a time, until there
// are too few left, `to` has 4,096 bytes, or one is wrong, which it leaves to
// whoever calls to find. They give how many digits they turned.
#if defined(BZ_X86) || defined(BZ_ARM)
#define BZ_DIGITS 1
struct Digits {
#ifdef BZ_X86
  using V = __m128i;
  static V all(int x) noexcept { return _mm_set1_epi8(static_cast<char>(x)); }
  static V plus(V a, V b) noexcept { return _mm_add_epi8(a, b); }
  static V either(V a, V b) noexcept { return _mm_or_si128(a, b); }
  static V both(V a, V b) noexcept { return _mm_and_si128(a, b); }
  // upto: 255 where a is b at the most.
  static V upto(V a, V b) noexcept { return _mm_cmpeq_epi8(_mm_min_epu8(a, b), a); }
  static bool every(V a) noexcept { return _mm_movemask_epi8(a) == 0xFFFF; }
#else
  using V = uint8x16_t;
  static V all(int x) noexcept { return vdupq_n_u8(static_cast<std::uint8_t>(x)); }
  static V plus(V a, V b) noexcept { return vaddq_u8(a, b); }
  static V either(V a, V b) noexcept { return vorrq_u8(a, b); }
  static V both(V a, V b) noexcept { return vandq_u8(a, b); }
  static V upto(V a, V b) noexcept { return vcleq_u8(a, b); }
  static bool every(V a) noexcept { return vminvq_u8(a) == 255; }
#endif
  // span puts in `value` what x stands for where it is one of the n + 1 from
  // `first` on, which stand for `is` and what follows, and notes that in `known`.
  static void span(V x, int first, int n, int is, V& value, V& known) noexcept {
    const V at = plus(x, all(-first));
    const V in = upto(at, all(n));
    value = either(value, both(in, plus(at, all(is))));
    known = either(known, in);
  }
  static V hex(V x, V& known) noexcept {
    V value = all(0);
    span(x, '0', 9, 0, value, known);
    span(either(x, all(32)), 'a', 5, 10, value, known);
    return value;
  }
  static V base64(V x, V& known) noexcept {
    V value = all(0);
    span(x, 'A', 25, 0, value, known);
    span(x, 'a', 25, 26, value, known);
    span(x, '0', 9, 52, value, known);
    span(x, '+', 0, 62, value, known);
    span(x, '/', 0, 63, value, known);
    return value;
  }
};
#endif

inline std::size_t hex_digits([[maybe_unused]] const std::uint8_t* p,
                              [[maybe_unused]] std::size_t n, [[maybe_unused]] std::uint8_t* to) {
  std::size_t i = 0;
#ifdef BZ_DIGITS
  using D = Digits;
  for (n = std::min<std::size_t>(n, 8192); n - i >= 32; i += 32) {
    D::V k0 = D::all(0);
    D::V k1 = D::all(0);
    const D::V a = D::hex(get<D::V>(p + i), k0);
    const D::V b = D::hex(get<D::V>(p + i + 16), k1);
    if (!D::every(D::both(k0, k1))) break;
#ifdef BZ_X86
    const __m128i low = _mm_set1_epi16(255);
    const auto pairs = [&](__m128i x) {
      return _mm_or_si128(_mm_slli_epi16(_mm_and_si128(x, low), 4), _mm_srli_epi16(x, 8));
    };
    set(to + (i / 2), _mm_packus_epi16(pairs(a), pairs(b)));
#else
    vst1q_u8(to + (i / 2), vsliq_n_u8(vuzp2q_u8(a, b), vuzp1q_u8(a, b), 4));
#endif
  }
#endif
  return i;
}

// base64_digits leaves the last sixteen at least, where the padding is.
inline std::size_t base64_digits([[maybe_unused]] const std::uint8_t* p,
                                 [[maybe_unused]] std::size_t n,
                                 [[maybe_unused]] std::uint8_t* to) {
  std::size_t i = 0;
#ifdef BZ_DIGITS
  using D = Digits;
#ifdef BZ_X86
  for (n = std::min<std::size_t>(n, 5440); n - i > 16; i += 16, to += 12) {
    __m128i known = D::all(0);
    const __m128i x = D::base64(get<D::V>(p + i), known);
    if (!D::every(known)) break;
    // Four of six bits, the first in the lowest byte, become 24 bits in 32, and two of
    // those 48 in 64.
    const __m128i two = _mm_or_si128(_mm_slli_epi16(_mm_and_si128(x, _mm_set1_epi16(255)), 6),
                                     _mm_srli_epi16(x, 8));
    const __m128i four = _mm_madd_epi16(two, _mm_set1_epi32(0x00011000));
    const auto out = [](std::uint8_t* q, std::uint64_t v) {
      const std::uint64_t six = __builtin_bswap64((v << 40U) | ((v >> 32U) << 16U));
      std::memcpy(q, &six, sizeof six);
    };
    out(to, static_cast<std::uint64_t>(_mm_cvtsi128_si64(four)));
    out(to + 6, static_cast<std::uint64_t>(_mm_cvtsi128_si64(_mm_unpackhi_epi64(four, four))));
  }
#else
  for (n = std::min<std::size_t>(n, 5440); n - i > 80; i += 64, to += 48) {
    const uint8x16x4_t x = vld4q_u8(p + i);
    D::V known[4] = {D::all(0), D::all(0), D::all(0), D::all(0)};
    const D::V a = D::base64(x.val[0], known[0]);
    const D::V b = D::base64(x.val[1], known[1]);
    const D::V c = D::base64(x.val[2], known[2]);
    const D::V d = D::base64(x.val[3], known[3]);
    if (!D::every(D::both(D::both(known[0], known[1]), D::both(known[2], known[3])))) break;
    const uint8x16x3_t out = {
        {
            vsliq_n_u8(vshrq_n_u8(b, 4), a, 2),
            vsliq_n_u8(vshrq_n_u8(c, 2), b, 4),
            vsliq_n_u8(d, c, 6),
        },
    };
    vst3q_u8(to, out);
  }
#endif
#endif
  return i;
}

// order is -1, 0 or 1 as the n bytes of a come before those of b, are the same,
// or come after.
inline int order(const std::uint8_t* a, const std::uint8_t* b, std::size_t n) {
  const int c = n == 0 ? 0 : std::memcmp(a, b, n);
  return static_cast<int>(c > 0) - static_cast<int>(c < 0);
}
// place is where the first x of the n bytes is, or n.
inline std::size_t place(const std::uint8_t* p, std::size_t n, std::uint8_t x) {
  const void* const at = n == 0 ? nullptr : __builtin_memchr(p, x, n);
  return at == nullptr ? n : static_cast<std::size_t>(static_cast<const std::uint8_t*>(at) - p);
}

// AES by the processor, and the multiplication without carries that GCM's
// checksum is made of. Where there is neither, aes_ctr and ghash do nothing and
// say so. BZ_AES is what such a function is compiled for.
#if defined(BZ_ARM) && defined(__ARM_FEATURE_AES)
#define BZ_AES
inline constexpr bool aes_fast = true;
#elif defined(BZ_ARM_ASK)
#define BZ_AES __attribute__((target("+aes")))
inline const bool aes_fast = has(HWCAP_AES | HWCAP_PMULL);
#elif defined(BZ_X86)
#define BZ_AES __attribute__((target("aes,pclmul,ssse3")))
inline const bool aes_fast = has(cpu.one, bit_AES | bit_PCLMUL | bit_SSSE3);
#endif

#ifdef BZ_AES
#ifdef BZ_ARM
using Block = uint8x16_t;
BZ_AES inline Block mix(Block a, Block b) { return veorq_u8(a, b); }
// flip turns the bits of each byte round, so that a number of GCM's field has
// the factor of x to the power of i in bit i.
BZ_AES inline Block flip(Block x) { return vrbitq_u8(x); }
template <int high_a, int high_b>
BZ_AES inline Block times(Block a, Block b) {
  return vreinterpretq_u8_p128(vmull_p64(vgetq_lane_u64(vreinterpretq_u64_u8(a), high_a),
                                         vgetq_lane_u64(vreinterpretq_u64_u8(b), high_b)));
}
BZ_AES inline Block up8(Block x) { return vextq_u8(vdupq_n_u8(0), x, 8); }
BZ_AES inline Block down8(Block x) { return vextq_u8(x, vdupq_n_u8(0), 8); }
#else
using Block = __m128i;
BZ_AES inline Block mix(Block a, Block b) { return _mm_xor_si128(a, b); }
BZ_AES inline Block flip(Block x) {
  const Block half = _mm_set1_epi8(15);
  const Block high =
      _mm_setr_epi8(0, -128, 64, -64, 32, -96, 96, -32, 16, -112, 80, -48, 48, -80, 112, -16);
  const Block low = _mm_setr_epi8(0, 8, 4, 12, 2, 10, 6, 14, 1, 9, 5, 13, 3, 11, 7, 15);
  return _mm_or_si128(_mm_shuffle_epi8(high, _mm_and_si128(x, half)),
                      _mm_shuffle_epi8(low, _mm_and_si128(_mm_srli_epi16(x, 4), half)));
}
template <int high_a, int high_b>
BZ_AES inline Block times(Block a, Block b) {
  return _mm_clmulepi64_si128(a, b, high_a + (16 * high_b));
}
BZ_AES inline Block up8(Block x) { return _mm_slli_si128(x, 8); }
BZ_AES inline Block down8(Block x) { return _mm_srli_si128(x, 8); }
#endif

// encrypt_blocks encrypts n blocks at once: the processor starts a round of one
// while those of the others are on their way.
template <int n>
BZ_AES inline void encrypt_blocks(Block (&x)[n], const Block* keys, int rounds) {
#ifdef BZ_ARM
  for (int r = 0; r + 1 < rounds; r++)
    for (Block& b : x) b = vaesmcq_u8(vaeseq_u8(b, keys[r]));
  for (Block& b : x) b = mix(vaeseq_u8(b, keys[rounds - 1]), keys[rounds]);
#else
  for (Block& b : x) b = mix(b, keys[0]);
  for (int r = 1; r < rounds; r++)
    for (Block& b : x) b = _mm_aesenc_si128(b, keys[r]);
  for (Block& b : x) b = _mm_aesenclast_si128(b, keys[rounds]);
#endif
}

// next_block is the counter, which it then counts up: 128 bits, highest first.
BZ_AES inline Block next_block(std::uint64_t (&count)[2]) {
  const std::uint64_t b[2] = {__builtin_bswap64(count[0]), __builtin_bswap64(count[1])};
  if (++count[1] == 0) ++count[0];
  return get<Block>(b);
}

BZ_AES inline void aes_ctr_fast(const std::uint32_t* words, int rounds, std::uint8_t* counter,
                                std::uint8_t* p, std::size_t n) {
  Block keys[15];
  for (int i = 0; i <= rounds; i++) keys[i] = get<Block>(words + (std::ptrdiff_t{4} * i));
  std::uint64_t count[2];
  std::memcpy(count, counter, sizeof count);
  for (std::uint64_t& c : count) c = __builtin_bswap64(c);
  std::size_t i = 0;
  for (; n - i >= 128; i += 128) {
    Block x[8];
    for (Block& b : x) b = next_block(count);
    encrypt_blocks(x, keys, rounds);
    for (std::size_t k = 0; k < 8; k++)
      set(p + i + (16 * k), mix(get<Block>(p + i + (16 * k)), x[k]));
  }
  while (i < n) {
    Block x[1] = {next_block(count)};
    encrypt_blocks(x, keys, rounds);
    std::uint8_t rest[16] = {};
    const std::size_t some = n - i < 16 ? n - i : 16;
    std::memcpy(rest, p + i, some);
    set(rest, mix(get<Block>(rest), x[0]));
    std::memcpy(p + i, rest, some);
    i += some;
  }
  for (std::uint64_t& c : count) c = __builtin_bswap64(c);
  std::memcpy(counter, count, sizeof count);
}

// Wide is a product before it is brought back to 128 bits.
struct Wide {
  Block low;
  Block middle;
  Block high;
};
BZ_AES inline Wide product(Block a, Block b) {
  return Wide{
      .low = times<0, 0>(a, b),
      .middle = mix(times<0, 1>(a, b), times<1, 0>(a, b)),
      .high = times<1, 1>(a, b),
  };
}
BZ_AES inline Wide both(const Wide& a, const Wide& b) {
  return Wide{
      .low = mix(a.low, b.low),
      .middle = mix(a.middle, b.middle),
      .high = mix(a.high, b.high),
  };
}
// In the field x^128 is x^7 + x^2 + x + 1, which is 0x87.
BZ_AES inline Block reduced(const Wide& w) {
  const std::uint64_t by[2] = {0x87, 0};
  const Block low = mix(w.low, up8(w.middle));
  const Block high = mix(w.high, down8(w.middle));
  const Block top = times<1, 0>(high, get<Block>(by));
  const Block rest = times<0, 0>(mix(high, down8(top)), get<Block>(by));
  return mix(low, mix(up8(top), rest));
}

BZ_AES inline void ghash_fast(const std::uint8_t* h, std::uint8_t* y, const std::uint8_t* p,
                              std::size_t n) {
  Block powers[4];
  powers[0] = flip(get<Block>(h));
  for (int i = 1; i < 4; i++) powers[i] = reduced(product(powers[i - 1], powers[0]));
  Block sum = flip(get<Block>(y));
  std::size_t i = 0;
  for (; n - i >= 64; i += 64) {
    const Wide a = product(mix(sum, flip(get<Block>(p + i))), powers[3]);
    const Wide b = product(flip(get<Block>(p + i + 16)), powers[2]);
    const Wide c = product(flip(get<Block>(p + i + 32)), powers[1]);
    const Wide d = product(flip(get<Block>(p + i + 48)), powers[0]);
    sum = reduced(both(both(a, b), both(c, d)));
  }
  while (i < n) {
    std::uint8_t last[16] = {};
    const std::size_t some = n - i < 16 ? n - i : 16;
    std::memcpy(last, p + i, some);
    sum = reduced(product(mix(sum, flip(get<Block>(last))), powers[0]));
    i += some;
  }
  set(y, flip(sum));
}

// Each block of CBC waits for the one before to be encrypted, but decrypted they
// can be eight at once.
BZ_AES inline void cbc_encrypt_fast(const std::uint32_t* words, int rounds, std::uint8_t* iv,
                                    std::uint8_t* p, std::size_t n) {
  Block keys[15];
  for (int i = 0; i <= rounds; i++) keys[i] = get<Block>(words + (std::ptrdiff_t{4} * i));
  Block x[1] = {get<Block>(iv)};
  for (std::size_t i = 0; i + 16 <= n; i += 16) {
    x[0] = mix(x[0], get<Block>(p + i));
    encrypt_blocks(x, keys, rounds);
    set(p + i, x[0]);
  }
  set(iv, x[0]);
}
template <int n>
BZ_AES inline void decrypt_blocks(Block (&x)[n], const Block* keys, int rounds) {
#ifdef BZ_ARM
  for (int r = 0; r + 1 < rounds; r++)
    for (Block& b : x) b = vaesimcq_u8(vaesdq_u8(b, keys[r]));
  for (Block& b : x) b = mix(vaesdq_u8(b, keys[rounds - 1]), keys[rounds]);
#else
  for (Block& b : x) b = mix(b, keys[0]);
  for (int r = 1; r < rounds; r++)
    for (Block& b : x) b = _mm_aesdec_si128(b, keys[r]);
  for (Block& b : x) b = _mm_aesdeclast_si128(b, keys[rounds]);
#endif
}
BZ_AES inline void cbc_decrypt_fast(const std::uint32_t* words, int rounds, std::uint8_t* iv,
                                    std::uint8_t* p, std::size_t n) {
  Block keys[15];  // from the last to the first
  for (int i = 0; i <= rounds; i++) {
    const auto k = get<Block>(words + (std::ptrdiff_t{4} * (rounds - i)));
#ifdef BZ_ARM
    keys[i] = i == 0 || i == rounds ? k : vaesimcq_u8(k);
#else
    keys[i] = i == 0 || i == rounds ? k : _mm_aesimc_si128(k);
#endif
  }
  auto last = get<Block>(iv);
  std::size_t i = 0;
  for (; i + 128 <= n; i += 128) {
    Block x[8];
    Block was[8];
    for (std::size_t k = 0; k < 8; k++) x[k] = was[k] = get<Block>(p + i + (16 * k));
    decrypt_blocks(x, keys, rounds);
    set(p + i, mix(x[0], last));
    for (std::size_t k = 1; k < 8; k++) set(p + i + (16 * k), mix(x[k], was[k - 1]));
    last = was[7];
  }
  for (; i + 16 <= n; i += 16) {
    const auto was = get<Block>(p + i);
    Block x[1] = {was};
    decrypt_blocks(x, keys, rounds);
    set(p + i, mix(x[0], last));
    last = was;
  }
  set(iv, last);
}

#ifdef BZ_X86_WIDE
// The same as aes_ctr_fast and ghash_fast on two blocks to a register, which
// processors have had since about 2020; both do what fills 256 bytes and give
// how much that was.
#define BZ_WIDE __attribute__((target("avx2,aes,vaes,pclmul,vpclmulqdq,ssse3")))
inline const bool wide_fast = aes_fast && cpu.wide && has(cpu.later, bit_VAES | bit_VPCLMULQDQ);

using Pair = __m256i;
BZ_WIDE inline Pair pair(const void* p) { return _mm256_loadu_si256(static_cast<const Pair*>(p)); }

BZ_WIDE inline std::size_t aes_ctr_wide(const std::uint32_t* words, int rounds,
                                        std::uint8_t* counter, std::uint8_t* p, std::size_t n) {
  std::uint64_t high = 0;
  std::uint64_t low = 0;
  std::memcpy(&high, counter, 8);
  std::memcpy(&low, counter + 8, 8);
  low = __builtin_bswap64(low);
  // Without a carry out of the low half, which would take 2^64 blocks from 0.
  if (n < 256 || low > UINT64_MAX - (n / 16) - 16) return 0;
  Pair keys[15];
  for (int i = 0; i <= rounds; i++)
    keys[i] = _mm256_broadcastsi128_si256(get<Block>(words + (std::ptrdiff_t{4} * i)));
  // The high half stays as it is; the low one is counted, then turned round.
  const Pair turn = _mm256_setr_epi8(0, 1, 2, 3, 4, 5, 6, 7, 15, 14, 13, 12, 11, 10, 9, 8, 0, 1, 2,
                                     3, 4, 5, 6, 7, 15, 14, 13, 12, 11, 10, 9, 8);
  const auto h = static_cast<long long>(high);
  const auto low_half = static_cast<long long>(low);
  Pair count = _mm256_set_epi64x(low_half + 1, h, low_half, h);
  const Pair two = _mm256_set_epi64x(2, 0, 2, 0);
  std::size_t i = 0;
  for (; n - i >= 256; i += 256) {
    Pair x[8];
    for (Pair& b : x) {
      b = _mm256_xor_si256(_mm256_shuffle_epi8(count, turn), keys[0]);
      count = _mm256_add_epi64(count, two);
    }
    for (int r = 1; r < rounds; r++)
      for (Pair& b : x) b = _mm256_aesenc_epi128(b, keys[r]);
    for (std::size_t k = 0; k < 8; k++) {
      std::uint8_t* const at = p + i + (32 * k);
      const Pair key = _mm256_xor_si256(keys[rounds], pair(at));
      _mm256_storeu_si256(reinterpret_cast<Pair*>(at), _mm256_aesenclast_epi128(x[k], key));
    }
  }
  low = __builtin_bswap64(low + (i / 16));
  std::memcpy(counter + 8, &low, 8);
  return i;
}

BZ_WIDE inline Pair flip_pair(Pair x) {
  const Pair half = _mm256_set1_epi8(15);
  const Pair high = _mm256_broadcastsi128_si256(
      _mm_setr_epi8(0, -128, 64, -64, 32, -96, 96, -32, 16, -112, 80, -48, 48, -80, 112, -16));
  const Pair low = _mm256_broadcastsi128_si256(
      _mm_setr_epi8(0, 8, 4, 12, 2, 10, 6, 14, 1, 9, 5, 13, 3, 11, 7, 15));
  return _mm256_or_si256(_mm256_shuffle_epi8(high, _mm256_and_si256(x, half)),
                         _mm256_shuffle_epi8(low, _mm256_and_si256(_mm256_srli_epi16(x, 4), half)));
}
BZ_WIDE inline __m128i folded(Pair x) {
  return _mm_xor_si128(_mm256_castsi256_si128(x), _mm256_extracti128_si256(x, 1));
}
BZ_WIDE inline std::size_t ghash_wide(const std::uint8_t* h, std::uint8_t* y, const std::uint8_t* p,
                                      std::size_t n) {
  if (n < 256) return 0;
  // The 16th power down to the first, for the first block down to the last.
  Block powers[16];
  powers[15] = flip(get<Block>(h));
  for (int i = 14; i >= 0; i--) powers[i] = reduced(product(powers[i + 1], powers[15]));
  Block sum = flip(get<Block>(y));
  std::size_t i = 0;
  for (; n - i >= 256; i += 256) {
    Pair low = _mm256_setzero_si256();
    Pair middle = low;
    Pair high = low;
#pragma GCC unroll 8
    for (std::size_t k = 0; k < 8; k++) {
      Pair x = flip_pair(pair(p + i + (32 * k)));
      if (k == 0) x = _mm256_xor_si256(x, _mm256_zextsi128_si256(sum));
      const Pair by = pair(powers + (2 * k));
      low = _mm256_xor_si256(low, _mm256_clmulepi64_epi128(x, by, 0x00));
      high = _mm256_xor_si256(high, _mm256_clmulepi64_epi128(x, by, 0x11));
      middle = _mm256_xor_si256(middle, _mm256_xor_si256(_mm256_clmulepi64_epi128(x, by, 0x01),
                                                         _mm256_clmulepi64_epi128(x, by, 0x10)));
    }
    sum = reduced(Wide{.low = folded(low), .middle = folded(middle), .high = folded(high)});
  }
  set(y, flip(sum));
  return i;
}
#endif
#endif

inline bool aes_ctr([[maybe_unused]] const std::uint32_t* words, [[maybe_unused]] int rounds,
                    [[maybe_unused]] std::uint8_t* counter, [[maybe_unused]] std::uint8_t* p,
                    [[maybe_unused]] std::size_t n) {
#ifdef BZ_AES
  if (aes_fast) {
#ifdef BZ_X86_WIDE
    const std::size_t done = wide_fast ? aes_ctr_wide(words, rounds, counter, p, n) : 0;
#else
    const std::size_t done = 0;
#endif
    aes_ctr_fast(words, rounds, counter, p + done, n - done);
    return true;
  }
#endif
  return false;
}

inline bool ghash([[maybe_unused]] const std::uint8_t* h, [[maybe_unused]] std::uint8_t* y,
                  [[maybe_unused]] const std::uint8_t* p, [[maybe_unused]] std::size_t n) {
#ifdef BZ_AES
  if (aes_fast) {
#ifdef BZ_X86_WIDE
    const std::size_t done = wide_fast ? ghash_wide(h, y, p, n) : 0;
#else
    const std::size_t done = 0;
#endif
    ghash_fast(h, y, p + done, n - done);
    return true;
  }
#endif
  return false;
}

inline bool aes_cbc([[maybe_unused]] const std::uint32_t* words, [[maybe_unused]] int rounds,
                    [[maybe_unused]] std::uint8_t* iv, [[maybe_unused]] std::uint8_t* p,
                    [[maybe_unused]] std::size_t n, [[maybe_unused]] bool back) {
#ifdef BZ_AES
  if (aes_fast) {
    if (back) {
      cbc_decrypt_fast(words, rounds, iv, p, n);
    } else {
      cbc_encrypt_fast(words, rounds, iv, p, n);
    }
    return true;
  }
#endif
  return false;
}
}  // namespace simd
#endif
