#ifdef BZ_PKI
// Keys, certificates and TLS, by OpenSSL: std.crypto.ecdsa and its
// neighbours, std.crypto.x509 and std.crypto.tls. Keys are PKCS#8 (private)
// and SubjectPublicKeyInfo (public), in DER.
namespace pki {

template <auto F>
struct Free {
  template <class T>
  void operator()(T* p) const {
    F(p);
  }
};
using Key = std::unique_ptr<EVP_PKEY, Free<EVP_PKEY_free>>;
using KeyCtx = std::unique_ptr<EVP_PKEY_CTX, Free<EVP_PKEY_CTX_free>>;
using MdCtx = std::unique_ptr<EVP_MD_CTX, Free<EVP_MD_CTX_free>>;
using Pkcs8 = std::unique_ptr<PKCS8_PRIV_KEY_INFO, Free<PKCS8_PRIV_KEY_INFO_free>>;
using Cert = std::unique_ptr<X509, Free<X509_free>>;
using Bio = std::unique_ptr<BIO, Free<BIO_free>>;
using Time = std::unique_ptr<ASN1_TIME, Free<ASN1_TIME_free>>;
using Name = std::unique_ptr<X509_NAME, Free<X509_NAME_free>>;
using Big = std::unique_ptr<BIGNUM, Free<BN_free>>;
using Names = std::unique_ptr<GENERAL_NAMES, Free<GENERAL_NAMES_free>>;
using Extension = std::unique_ptr<X509_EXTENSION, Free<X509_EXTENSION_free>>;
using Store = std::unique_ptr<X509_STORE, Free<X509_STORE_free>>;
using StoreCtx = std::unique_ptr<X509_STORE_CTX, Free<X509_STORE_CTX_free>>;
using Request = std::unique_ptr<X509_REQ, Free<X509_REQ_free>>;
struct FreeChain {
  void operator()(STACK_OF(X509) * p) const { sk_X509_pop_free(p, X509_free); }
};
using Chain = std::unique_ptr<STACK_OF(X509), FreeChain>;

// What the contracts call their errors.
constexpr int bad_key = -1;
constexpr int forged = -2;
constexpr int malformed = -3;
constexpr int untrusted = -4;
constexpr int expired = -5;
constexpr int wrong_name = -6;
constexpr int too_long = -7;
constexpr int end = -8;
constexpr int stale = -9;
constexpr int timeout = -10;
constexpr int closed = -11;
constexpr int failed = -12;

using Bytes = const unsigned char*;

// Clean empties OpenSSL's list of errors when a function ends, however it ends:
// what is left there, whoever asks OpenSSL next takes for its own. Each function
// that a contract or TLS calls has one.
struct Clean {
  Clean() = default;
  Clean(const Clean&) = delete;
  Clean& operator=(const Clean&) = delete;
  ~Clean() { ERR_clear_error(); }
};

// No question about a password is ever asked on the terminal.
inline int no_password(char* /*to*/, int /*n*/, int /*writing*/, void* /*user*/) { return -1; }

// fits is n as OpenSSL takes a length, or -1.
inline int fits(std::size_t n) { return n <= 0x3FFFFFFF ? static_cast<int>(n) : -1; }

inline bool sound(const Key& k, int type) {
  if (!k || EVP_PKEY_get_base_id(k.get()) != type) return false;
  return type != EVP_PKEY_RSA || EVP_PKEY_get_bits(k.get()) >= 1024;
}

// whole is what Read makes of the n bytes of DER at p, if it takes all of them.
template <class Owner, auto Read>
Owner whole(Bytes p, std::size_t n) {
  const Bytes stop = p + n;
  if (fits(n) <= 0) return nullptr;
  Owner x(Read(nullptr, &p, fits(n)));
  return p == stop ? std::move(x) : nullptr;
}
inline Key read_private(Bytes p, std::size_t n) { return whole<Key, d2i_AutoPrivateKey>(p, n); }
inline Key read_public(Bytes p, std::size_t n) { return whole<Key, d2i_PUBKEY>(p, n); }
inline Cert read_cert(Bytes p, std::size_t n) { return whole<Cert, d2i_X509>(p, n); }

// put writes x in DER, when there is room for it.
template <class W, class T>
int put(W write, T* x, unsigned char* out, std::size_t cap) {
  const int n = write(x, nullptr);
  if (n <= 0) return failed;
  if (static_cast<std::size_t>(n) > cap) return too_long;
  return write(x, &out);
}

inline int write_private(const Key& k, unsigned char* out, std::size_t cap) {
  if (!k) return failed;
  const Pkcs8 p(EVP_PKEY2PKCS8(k.get()));
  return p ? put(i2d_PKCS8_PRIV_KEY_INFO, p.get(), out, cap) : failed;
}

inline int generate(const char* kind, const char* curve, int bits, unsigned char* out,
                    std::size_t cap) {
  const Clean at_end;
  EVP_PKEY* k = nullptr;
  // NOLINTBEGIN(cppcoreguidelines-pro-type-vararg)
  if (curve != nullptr)
    k = EVP_PKEY_Q_keygen(nullptr, nullptr, kind, curve);
  else if (bits > 0)
    k = EVP_PKEY_Q_keygen(nullptr, nullptr, kind, static_cast<std::size_t>(bits));
  else
    k = EVP_PKEY_Q_keygen(nullptr, nullptr, kind);
  // NOLINTEND(cppcoreguidelines-pro-type-vararg)
  return write_private(Key(k), out, cap);
}

inline int from_seed(Bytes seed, unsigned char* out, std::size_t cap) {
  const Clean at_end;
  return write_private(Key(EVP_PKEY_new_raw_private_key(EVP_PKEY_ED25519, nullptr, seed, 32)), out,
                       cap);
}

inline int public_of(int type, Bytes key, std::size_t n, unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Key k = read_private(key, n);
  return sound(k, type) ? put(i2d_PUBKEY, k.get(), out, cap) : bad_key;
}

enum class Pad : std::uint8_t { None, Pkcs1, Pss };

// prepare sets how a digest is signed: its length says which SHA-2 it is of.
inline bool prepare(EVP_PKEY_CTX* c, Pad pad, std::size_t digest) {
  if (pad == Pad::None) return true;
  const EVP_MD* md = EVP_sha512();
  if (digest == 32) md = EVP_sha256();
  if (digest == 48) md = EVP_sha384();
  if (EVP_PKEY_CTX_set_rsa_padding(
          c, pad == Pad::Pss ? RSA_PKCS1_PSS_PADDING : RSA_PKCS1_PADDING) <= 0 ||
      EVP_PKEY_CTX_set_signature_md(c, md) <= 0)
    return false;
  return pad != Pad::Pss || EVP_PKEY_CTX_set_rsa_pss_saltlen(c, RSA_PSS_SALTLEN_DIGEST) > 0;
}

// run does the operation Do of OpenSSL's, which Begin begins and set completes, on
// the n bytes of xs with key k. It gives the size of the result, or `wrong`.
template <auto Begin, auto Do, class F>
int run(const Key& k, F set, Bytes xs, std::size_t n, unsigned char* out, std::size_t cap,
        int wrong) {
  const KeyCtx c(EVP_PKEY_CTX_new(k.get(), nullptr));
  std::size_t len = cap;
  const bool ok = c && Begin(c.get()) == 1 && set(c.get()) && Do(c.get(), out, &len, xs, n) == 1;
  return ok ? static_cast<int>(len) : wrong;
}

// Ed25519 and ML-DSA sign a message as it is, the latter with what `how` adds; RSA
// and ECDSA sign a digest of it.
inline int sign_message(const Key& k, const OSSL_PARAM* how, Bytes xs, std::size_t n,
                        unsigned char* out, std::size_t cap) {
  const MdCtx c(EVP_MD_CTX_new());
  std::size_t len = cap;
  const bool ok =
      c && EVP_DigestSignInit_ex(c.get(), nullptr, nullptr, nullptr, nullptr, k.get(), how) == 1 &&
      EVP_DigestSign(c.get(), out, &len, xs, n) == 1;
  return ok ? static_cast<int>(len) : failed;
}

inline int verify_message(const Key& k, const OSSL_PARAM* how, Bytes xs, std::size_t n,
                          Bytes signature, std::size_t signature_n) {
  const MdCtx c(EVP_MD_CTX_new());
  const bool ok =
      c &&
      EVP_DigestVerifyInit_ex(c.get(), nullptr, nullptr, nullptr, nullptr, k.get(), how) == 1 &&
      EVP_DigestVerify(c.get(), signature, signature_n, xs, n) == 1;
  return ok ? 0 : forged;
}

inline int sign(int type, Pad pad, Bytes key, std::size_t key_n, Bytes xs, std::size_t n,
                unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Key k = read_private(key, key_n);
  if (!sound(k, type)) return bad_key;
  if (type == EVP_PKEY_ED25519) return sign_message(k, nullptr, xs, n, out, cap);
  const auto set = [&](EVP_PKEY_CTX* c) { return prepare(c, pad, n); };
  return run<EVP_PKEY_sign_init, EVP_PKEY_sign>(k, set, xs, n, out, cap, failed);
}

inline int verify(int type, Pad pad, Bytes key, std::size_t key_n, Bytes xs, std::size_t n,
                  Bytes signature, std::size_t signature_n) {
  const Clean at_end;
  const Key k = read_public(key, key_n);
  if (!sound(k, type)) return bad_key;
  if (type == EVP_PKEY_ED25519) return verify_message(k, nullptr, xs, n, signature, signature_n);
  const KeyCtx c(EVP_PKEY_CTX_new(k.get(), nullptr));
  const bool ok = c && EVP_PKEY_verify_init(c.get()) == 1 && prepare(c.get(), pad, n) &&
                  EVP_PKEY_verify(c.get(), signature, signature_n, xs, n) == 1;
  return ok ? 0 : forged;
}

inline bool oaep(EVP_PKEY_CTX* c) {
  return EVP_PKEY_CTX_set_rsa_padding(c, RSA_PKCS1_OAEP_PADDING) > 0 &&
         EVP_PKEY_CTX_set_rsa_oaep_md(c, EVP_sha256()) > 0 &&
         EVP_PKEY_CTX_set_rsa_mgf1_md(c, EVP_sha256()) > 0;
}

inline int encrypt(Bytes key, std::size_t key_n, Bytes xs, std::size_t n, unsigned char* out,
                   std::size_t cap) {
  const Clean at_end;
  const Key k = read_public(key, key_n);
  if (!sound(k, EVP_PKEY_RSA)) return bad_key;
  if (n + 66 > static_cast<std::size_t>(EVP_PKEY_get_size(k.get()))) return too_long;
  return run<EVP_PKEY_encrypt_init, EVP_PKEY_encrypt>(k, oaep, xs, n, out, cap, failed);
}

inline int decrypt(Bytes key, std::size_t key_n, Bytes xs, std::size_t n, unsigned char* out,
                   std::size_t cap) {
  const Clean at_end;
  const Key k = read_private(key, key_n);
  if (!sound(k, EVP_PKEY_RSA)) return bad_key;
  return run<EVP_PKEY_decrypt_init, EVP_PKEY_decrypt>(k, oaep, xs, n, out, cap, forged);
}

inline int shared(Bytes key, std::size_t key_n, Bytes peer, std::size_t peer_n, unsigned char* out,
                  std::size_t cap) {
  const Clean at_end;
  const Key k = read_private(key, key_n);
  const Key p = read_public(peer, peer_n);
  if (!sound(k, EVP_PKEY_X25519) && !sound(k, EVP_PKEY_EC)) return bad_key;
  if (!p) return bad_key;
  const KeyCtx c(EVP_PKEY_CTX_new(k.get(), nullptr));
  std::size_t len = cap;
  const bool ok = c && EVP_PKEY_derive_init(c.get()) == 1 &&
                  EVP_PKEY_derive_set_peer(c.get(), p.get()) == 1 &&
                  EVP_PKEY_derive(c.get(), out, &len) == 1;
  return ok ? static_cast<int>(len) : bad_key;
}

// The keys of FIPS 203 and 204 are made from a seed, and public ones are their
// bytes alone. OpenSSL has them from 3.5 on.
constexpr int unsupported = -13;

// octets is one setting of OpenSSL's, and the end of the list of them.
inline std::array<OSSL_PARAM, 2> octets(const char* name, Bytes p, std::size_t n) {
  // It is only read.
  // NOLINTNEXTLINE(cppcoreguidelines-pro-type-const-cast)
  auto* const own = const_cast<unsigned char*>(p);
  return {OSSL_PARAM_construct_octet_string(name, own, n), OSSL_PARAM_construct_end()};
}

inline Key of_seed(const char* kind, Bytes seed, std::size_t n) {
  const KeyCtx c(EVP_PKEY_CTX_new_from_name(nullptr, kind, nullptr));
  auto p = octets("seed", seed, n);
  EVP_PKEY* k = nullptr;
  const bool ok = c && EVP_PKEY_fromdata_init(c.get()) == 1 &&
                  EVP_PKEY_fromdata(c.get(), &k, EVP_PKEY_KEYPAIR, p.data()) == 1;
  return Key(ok ? k : nullptr);
}

// of_bytes puts the public key of n bytes at p in k; 0, or why it is none.
inline int of_bytes(const char* kind, Bytes p, std::size_t n, Key& k) {
  k.reset(EVP_PKEY_new_raw_public_key_ex(nullptr, kind, nullptr, p, n));
  if (k) return 0;
  const KeyCtx known(EVP_PKEY_CTX_new_from_name(nullptr, kind, nullptr));
  return known ? bad_key : unsupported;
}

inline int public_of_seed(const char* kind, Bytes seed, std::size_t n, unsigned char* out,
                          std::size_t cap) {
  const Clean at_end;
  const Key k = of_seed(kind, seed, n);
  std::size_t len = cap;
  if (!k) return unsupported;
  return EVP_PKEY_get_raw_public_key(k.get(), out, &len) == 1 ? static_cast<int>(len) : failed;
}

inline bool random(unsigned char* to, std::size_t n) {
  const Clean at_end;
  return RAND_bytes(to, static_cast<int>(n)) == 1;
}

inline const char* kem_of(int size) { return size == 768 ? "ML-KEM-768" : "ML-KEM-1024"; }

inline int encapsulate(Bytes pub, std::size_t pub_n, unsigned char* secret, unsigned char* out,
                       std::size_t cap) {
  const Clean at_end;
  if (pub_n != 1184 && pub_n != 1568) return bad_key;
  Key k;
  if (const int e = of_bytes(kem_of(pub_n == 1184 ? 768 : 1024), pub, pub_n, k); e != 0) return e;
  const KeyCtx c(EVP_PKEY_CTX_new(k.get(), nullptr));
  std::size_t len = cap;
  std::size_t secret_n = 32;
  const bool ok = c && EVP_PKEY_encapsulate_init(c.get(), nullptr) == 1 &&
                  EVP_PKEY_encapsulate(c.get(), out, &len, secret, &secret_n) == 1;
  return ok ? static_cast<int>(len) : bad_key;
}

inline int decapsulate(Bytes seed, Bytes hidden, std::size_t n, unsigned char* secret) {
  const Clean at_end;
  if (n != 1088 && n != 1568) return malformed;
  const Key k = of_seed(kem_of(n == 1088 ? 768 : 1024), seed, 64);
  if (!k) return unsupported;
  const KeyCtx c(EVP_PKEY_CTX_new(k.get(), nullptr));
  std::size_t secret_n = 32;
  const bool ok = c && EVP_PKEY_decapsulate_init(c.get(), nullptr) == 1 &&
                  EVP_PKEY_decapsulate(c.get(), secret, &secret_n, hidden, n) == 1;
  return ok ? 0 : malformed;
}

inline const char* dsa_of(int level) {
  if (level == 44) return "ML-DSA-44";
  return level == 65 ? "ML-DSA-65" : "ML-DSA-87";
}

// `use` is what a signature is for.
inline int dsa_sign(int level, Bytes seed, Bytes xs, std::size_t n, Bytes use, std::size_t use_n,
                    unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Key k = of_seed(dsa_of(level), seed, 32);
  if (!k) return unsupported;
  const auto how = octets("context-string", use, use_n);
  return sign_message(k, how.data(), xs, n, out, cap);
}

inline int dsa_verify(Bytes pub, std::size_t pub_n, Bytes xs, std::size_t n, Bytes use,
                      std::size_t use_n, Bytes signature, std::size_t signature_n) {
  const Clean at_end;
  if (pub_n != 1312 && pub_n != 1952 && pub_n != 2592) return bad_key;
  int level = 87;
  if (pub_n == 1312) level = 44;
  if (pub_n == 1952) level = 65;
  Key k;
  if (const int e = of_bytes(dsa_of(level), pub, pub_n, k); e != 0) return e;
  const auto how = octets("context-string", use, use_n);
  return verify_message(k, how.data(), xs, n, signature, signature_n);
}

// Certificates.
//
// What reads one field of a certificate (facts, name_of, serial, dns_name, cert_key)
// stays with OpenSSL on purpose, though std.encoding.asn1 could do it in Blaise. That
// would save some 60 lines here and take over 200 there, and OpenSSL would still check
// the chain: two readers of one certificate that do not agree. Of 60,000 damaged ones
// OpenSSL reads 11,887, of which a strict reader (Go's) refuses 2,208; it reads 126
// that OpenSSL refuses. Of the 128 roots of macOS it refuses one.

// read_chain reads the certificates of a PEM text; null when there is none,
// or one that is wrong.
inline Chain read_chain(Bytes p, std::size_t n) {
  if (fits(n) <= 0) return nullptr;
  const Bio in(BIO_new_mem_buf(p, fits(n)));
  Chain all(sk_X509_new_null());
  if (!in || !all) return nullptr;
  while (X509* x = PEM_read_bio_X509(in.get(), nullptr, no_password, nullptr)) {
    if (sk_X509_push(all.get(), x) <= 0) {
      X509_free(x);
      return nullptr;
    }
  }
  const bool ended = ERR_GET_REASON(ERR_peek_last_error()) == PEM_R_NO_START_LINE;
  return ended && sk_X509_num(all.get()) > 0 ? std::move(all) : nullptr;
}

// read_roots gives the certificates of a PEM text, or those of the system.
inline Store read_roots(Bytes p, std::size_t n) {
  Store s(X509_STORE_new());
  if (!s) return nullptr;
  if (n == 0) return X509_STORE_set_default_paths(s.get()) == 1 ? std::move(s) : nullptr;
  const Chain all = read_chain(p, n);
  if (!all) return nullptr;
  for (int i = 0; i < sk_X509_num(all.get()); i++)
    if (X509_STORE_add_cert(s.get(), sk_X509_value(all.get(), i)) != 1) return nullptr;
  return s;
}

// expect has a certificate be for host: a name, or an address in numbers. An
// empty one would match any.
inline bool expect(X509_VERIFY_PARAM* v, const char* host) {
  if (host[0] == 0) return false;
  X509_VERIFY_PARAM_set_hostflags(
      v, X509_CHECK_FLAG_NO_PARTIAL_WILDCARDS | X509_CHECK_FLAG_NEVER_CHECK_SUBJECT);
  X509_VERIFY_PARAM_set_flags(v, X509_V_FLAG_PARTIAL_CHAIN);
  return X509_VERIFY_PARAM_set1_ip_asc(v, host) == 1 ||
         X509_VERIFY_PARAM_set1_host(v, host, std::strlen(host)) == 1;
}

inline int verdict(long why) {
  switch (why) {
    case X509_V_OK: return failed;
    case X509_V_ERR_CERT_HAS_EXPIRED:
    case X509_V_ERR_CERT_NOT_YET_VALID: return expired;
    case X509_V_ERR_HOSTNAME_MISMATCH:
    case X509_V_ERR_IP_ADDRESS_MISMATCH: return wrong_name;
    default: return untrusted;
  }
}

inline int check(Bytes chain, std::size_t n, Bytes roots, std::size_t roots_n, const char* host,
                 std::int64_t at) {
  const Clean at_end;
  const Chain all = read_chain(chain, n);
  const Store store = read_roots(roots, roots_n);
  if (!all || !store) return malformed;
  const StoreCtx c(X509_STORE_CTX_new());
  if (!c || X509_STORE_CTX_init(c.get(), store.get(), sk_X509_value(all.get(), 0), all.get()) != 1)
    return failed;
  X509_VERIFY_PARAM* v = X509_STORE_CTX_get0_param(c.get());
  if (X509_STORE_CTX_set_default(c.get(), "ssl_server") != 1) return failed;
  if (!expect(v, host)) return wrong_name;
  X509_VERIFY_PARAM_set_time(v, static_cast<time_t>(at / 1000));
  return X509_verify_cert(c.get()) == 1 ? 0 : verdict(X509_STORE_CTX_get_error(c.get()));
}

struct Facts {
  std::int64_t not_before;
  std::int64_t not_after;
  bool authority;
};

inline bool millis(const ASN1_TIME* t, std::int64_t& to) {
  const Time epoch(ASN1_TIME_set(nullptr, 0));
  int days = 0;
  int seconds = 0;
  if (!epoch || ASN1_TIME_diff(&days, &seconds, epoch.get(), t) != 1) return false;
  to = ((static_cast<std::int64_t>(days) * 86400) + seconds) * 1000;
  return true;
}

inline int facts(Bytes p, std::size_t n, Facts* to) {
  const Clean at_end;
  const Cert x = read_cert(p, n);
  if (!x || !millis(X509_get0_notBefore(x.get()), to->not_before) ||
      !millis(X509_get0_notAfter(x.get()), to->not_after))
    return malformed;
  // Of one with an extension that it cannot read, OpenSSL says that it is no authority.
  if ((X509_get_extension_flags(x.get()) & EXFLAG_INVALID) != 0) return malformed;
  to->authority = X509_check_ca(x.get()) == 1;
  return 0;
}

inline int name_of(Bytes p, std::size_t n, bool issuer, unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Cert x = read_cert(p, n);
  if (!x) return malformed;
  const Bio to(BIO_new(BIO_s_mem()));
  const X509_NAME* name = issuer ? X509_get_issuer_name(x.get()) : X509_get_subject_name(x.get());
  constexpr unsigned long how =
      (XN_FLAG_RFC2253 & ~static_cast<unsigned long>(ASN1_STRFLGS_ESC_MSB));
  if (!to || X509_NAME_print_ex(to.get(), name, 0, how) < 0) return failed;
  const std::size_t size = BIO_ctrl_pending(to.get());
  if (size > cap) return too_long;
  return size == 0 ? 0 : BIO_read(to.get(), out, static_cast<int>(size));
}

inline int serial(Bytes p, std::size_t n, unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Cert x = read_cert(p, n);
  if (!x) return malformed;
  const Big b(ASN1_INTEGER_to_BN(X509_get0_serialNumber(x.get()), nullptr));
  if (!b) return malformed;
  if (static_cast<std::size_t>(BN_num_bytes(b.get())) > cap) return too_long;
  return BN_bn2bin(b.get(), out);
}

inline int dns_name(Bytes p, std::size_t n, std::int64_t at, unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Cert x = read_cert(p, n);
  if (!x) return malformed;
  int found = 0;  // -1 when it has no such names; else they cannot be read
  const Names all(static_cast<GENERAL_NAMES*>(
      X509_get_ext_d2i(x.get(), NID_subject_alt_name, &found, nullptr)));
  if (!all) return found == -1 ? end : malformed;
  for (int i = 0; i < sk_GENERAL_NAME_num(all.get()); i++) {
    int kind = 0;
    const void* v = GENERAL_NAME_get0_value(sk_GENERAL_NAME_value(all.get(), i), &kind);
    if (kind != GEN_DNS || at-- != 0) continue;
    const auto* s = static_cast<const ASN1_STRING*>(v);
    const auto* name = reinterpret_cast<const char*>(ASN1_STRING_get0_data(s));
    return copy_out({name, static_cast<std::size_t>(ASN1_STRING_length(s))}, out, cap, too_long);
  }
  return end;
}

inline int cert_key(Bytes p, std::size_t n, unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Cert x = read_cert(p, n);
  if (!x) return malformed;
  const Key k(X509_get_pubkey(x.get()));
  return k ? put(i2d_PUBKEY, k.get(), out, cap) : malformed;
}

// names_for is the list of the one name or address that host is.
inline Names names_for(const char* host) {
  Names all(sk_GENERAL_NAME_new_null());
  GENERAL_NAME* one = GENERAL_NAME_new();
  if (!all || one == nullptr || sk_GENERAL_NAME_push(all.get(), one) <= 0) {
    GENERAL_NAME_free(one);
    return nullptr;
  }
  if (ASN1_OCTET_STRING* ip = a2i_IPADDRESS(host)) {
    GENERAL_NAME_set0_value(one, GEN_IPADD, ip);
    return all;
  }
  ASN1_IA5STRING* s = ASN1_IA5STRING_new();
  if (s == nullptr) return nullptr;
  GENERAL_NAME_set0_value(one, GEN_DNS, s);
  return ASN1_STRING_set(s, host, -1) == 1 ? std::move(all) : nullptr;
}

// subject is CN=name, or empty for one longer than a CN may be.
inline Name subject(const char* name) {
  Name s(X509_NAME_new());
  if (!s || std::strlen(name) > 64) return s;
  const auto* text = reinterpret_cast<const unsigned char*>(name);
  if (X509_NAME_add_entry_by_txt(s.get(), "CN", MBSTRING_UTF8, text, -1, -1, 0) != 1)
    return nullptr;
  return s;
}

inline const EVP_MD* digest_for(const Key& k) {
  return EVP_PKEY_get_base_id(k.get()) == EVP_PKEY_ED25519 ? nullptr : EVP_sha256();
}

inline bool extend(X509* x, X509V3_CTX* c, int nid, const char* value) {
  const Extension e(X509V3_EXT_conf_nid(nullptr, c, nid, value));
  return e && X509_add_ext(x, e.get(), -1) == 1;
}

inline bool fill(X509* x, const char* name, const Key& subject_key, const Facts& f) {
  unsigned char raw[16];
  if (RAND_bytes(raw, sizeof raw) != 1) return false;
  raw[0] = static_cast<unsigned char>((raw[0] & 0x7FU) | 0x40U);
  const Big number(BN_bin2bn(raw, sizeof raw, nullptr));
  const Name s = subject(name);
  return number && s && X509_set_version(x, X509_VERSION_3) == 1 &&
         BN_to_ASN1_INTEGER(number.get(), X509_get_serialNumber(x)) != nullptr &&
         X509_set_subject_name(x, s.get()) == 1 &&
         ASN1_TIME_set(X509_getm_notBefore(x), static_cast<time_t>(f.not_before / 1000)) !=
             nullptr &&
         ASN1_TIME_set(X509_getm_notAfter(x), static_cast<time_t>(f.not_after / 1000)) != nullptr &&
         X509_set_pubkey(x, subject_key.get()) == 1;
}

// create makes a certificate for the public key, signed with key: by parent,
// or by itself when that is empty.
inline int create(const char* name, Bytes subject_key, std::size_t subject_n, const Facts& f,
                  Bytes parent, std::size_t parent_n, Bytes key, std::size_t key_n,
                  unsigned char* out, std::size_t cap) {
  const Clean at_end;
  const Key pub = read_public(subject_key, subject_n);
  const Key k = read_private(key, key_n);
  if (!pub || !k) return bad_key;
  const Cert x(X509_new());
  if (!x || !fill(x.get(), name, pub, f)) return malformed;
  const Cert up = parent_n != 0 ? read_cert(parent, parent_n) : nullptr;
  if (parent_n != 0 && !up) return malformed;
  X509* issuer = up ? up.get() : x.get();
  if (X509_check_private_key(issuer, k.get()) != 1) return bad_key;
  X509V3_CTX c;
  X509V3_set_ctx(&c, issuer, x.get(), nullptr, nullptr, 0);
  bool ok = X509_set_issuer_name(x.get(), X509_get_subject_name(issuer)) == 1 &&
            extend(x.get(), &c, NID_basic_constraints,
                   f.authority ? "critical,CA:TRUE" : "critical,CA:FALSE") &&
            extend(x.get(), &c, NID_key_usage,
                   f.authority ? "critical,digitalSignature,keyCertSign,cRLSign"
                               : "critical,digitalSignature,keyEncipherment") &&
            extend(x.get(), &c, NID_subject_key_identifier, "hash");
  if (ok && up) ok = extend(x.get(), &c, NID_authority_key_identifier, "keyid");
  if (ok && !f.authority) {
    const Names all = names_for(name);
    const int critical = std::strlen(name) > 64 ? 1 : 0;
    ok = all && extend(x.get(), &c, NID_ext_key_usage, "serverAuth,clientAuth") &&
         X509_add1_ext_i2d(x.get(), NID_subject_alt_name, all.get(), critical, 0) == 1;
  }
  ok = ok && X509_sign(x.get(), k.get(), digest_for(k)) > 0;
  return ok ? put(i2d_X509, x.get(), out, cap) : failed;
}

inline int request(const char* name, Bytes key, std::size_t key_n, unsigned char* out,
                   std::size_t cap) {
  const Clean at_end;
  const Key k = read_private(key, key_n);
  if (!k) return bad_key;
  const Request r(X509_REQ_new());
  const Name s = subject(name);
  const Names all = names_for(name);
  if (!r || !s || !all) return malformed;
  STACK_OF(X509_EXTENSION)* extra = nullptr;
  bool ok = X509V3_add1_i2d(&extra, NID_subject_alt_name, all.get(), 0, 0) == 1 &&
            X509_REQ_set_version(r.get(), X509_REQ_VERSION_1) == 1 &&
            X509_REQ_set_subject_name(r.get(), s.get()) == 1 &&
            X509_REQ_set_pubkey(r.get(), k.get()) == 1 &&
            X509_REQ_add_extensions(r.get(), extra) == 1;
  sk_X509_EXTENSION_pop_free(extra, X509_EXTENSION_free);
  ok = ok && X509_REQ_sign(r.get(), k.get(), digest_for(k)) > 0;
  return ok ? put(i2d_X509_REQ, r.get(), out, cap) : failed;
}

}  // namespace pki
#endif
