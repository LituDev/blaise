// kokke/tiny-AES-c (AES-128) against the Blaise port in bench/ports/aes.
extern "C" {
#include "aes.h"
}

#include <cstring>

#include "../bench.hpp"
#include "bzaes.cpp"

namespace a = m_crypto__aes;
using Vec = bz::Vec<std::uint8_t>;
using Block = bz::Array<std::uint8_t, 16>;

static void bytes(bench::Random& r, std::uint8_t* p, std::size_t n) {
  for (std::size_t i = 0; i < n; i++) p[i] = static_cast<std::uint8_t>(r.next());
}

int main() {
  bench::Random r{2026};
  const std::size_t big = 1 << 16;
  std::vector<std::uint8_t> ref(big);
  Vec buf;
  if (!buf.reserve(big)) bench::die("memory");
  int checked = 0;
  for (int i = 0; i < 3000; i++) {
    Block key, iv;
    bytes(r, key.data, 16);
    bytes(r, iv.data, 16);
    if (i % 5 == 0) std::memset(iv.data + r.next() % 16, 255, 1), std::memset(iv.data + 9, 255, 7);
    AES_ctx c;
    AES_init_ctx_iv(&c, key.data, iv.data);
    const a::Key_ k = a::f_expand(key);
    Block one;
    bytes(r, one.data, 16);
    Block enc, dec;
    a::f_encrypt(k, one, enc);
    a::f_decrypt(k, one, dec);
    Block renc = one, rdec = one;
    AES_ECB_encrypt(&c, renc.data);
    AES_ECB_decrypt(&c, rdec.data);
    if (!(enc == renc) || !(dec == rdec)) bench::die("a block differs");
    for (int mode = 0; mode < 3; mode++) {
      std::size_t n = r.next() % 700;
      if (mode < 2) n &= ~std::size_t{15};
      bytes(r, ref.data(), n);
      std::memcpy(buf.data, ref.data(), n);
      buf.len = n;
      AES_ctx_set_iv(&c, iv.data);
      Block v = iv;
      if (mode == 0) AES_CBC_encrypt_buffer(&c, ref.data(), n), (void)a::f_cbc_encrypt(k, v, buf);
      if (mode == 1) AES_CBC_decrypt_buffer(&c, ref.data(), n), (void)a::f_cbc_decrypt(k, v, buf);
      if (mode == 2) AES_CTR_xcrypt_buffer(&c, ref.data(), n), a::f_ctr(k, v, buf);
      if (std::memcmp(ref.data(), buf.data, n) != 0) bench::die("a buffer differs");
      if (std::memcmp(c.Iv, v.data, 16) != 0) bench::die("the next iv differs");
    }
    checked++;
  }
  std::printf("same output for %d keys, in every mode\n", checked);

  Block key, iv;
  bytes(r, key.data, 16);
  bytes(r, iv.data, 16);
  AES_ctx c;
  AES_init_ctx_iv(&c, key.data, iv.data);
  const a::Key_ k = a::f_expand(key);
  buf.len = big;
  bench::compare("AES-128 key setup", 20000, "M/s",
      [&] { for (int i = 0; i < 20000; i++) { key.data[0]++; AES_init_ctx(&c, key.data); bench::keep(c); } },
      [&] { for (int i = 0; i < 20000; i++) { key.data[0]++; auto e = a::f_expand(key); bench::keep(e); } });
  AES_init_ctx_iv(&c, key.data, iv.data);
  const double b = double(big);
  bench::compare("AES-128 CBC encrypt", b, "MB/s", [&] { AES_CBC_encrypt_buffer(&c, ref.data(), big); }, [&] { (void)a::f_cbc_encrypt(k, iv, buf); });
  bench::compare("AES-128 CBC decrypt", b, "MB/s", [&] { AES_CBC_decrypt_buffer(&c, ref.data(), big); }, [&] { (void)a::f_cbc_decrypt(k, iv, buf); });
  bench::compare("AES-128 CTR", b, "MB/s", [&] { AES_CTR_xcrypt_buffer(&c, ref.data(), big); }, [&] { a::f_ctr(k, iv, buf); });
}
