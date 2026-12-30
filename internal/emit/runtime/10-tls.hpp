#if defined(BZ_SOCK) && defined(BZ_TLS)
// What std.crypto.tls (12-sock.hpp) sets up in OpenSSL before a connection speaks: how it
// is to behave, the certificates, the name. Nothing here knows of a socket.
namespace sock::tls {

// Context is what the sessions of a listener, or of one connect, start from.
using Context = std::unique_ptr<SSL_CTX, pki::Free<SSL_CTX_free>>;

inline bool settle(SSL_CTX* c) {
  SSL_CTX_set_options(c, SSL_OP_NO_RENEGOTIATION);
  SSL_CTX_set_mode(c, SSL_MODE_ENABLE_PARTIAL_WRITE | SSL_MODE_ACCEPT_MOVING_WRITE_BUFFER);
  return SSL_CTX_set_min_proto_version(c, TLS1_2_VERSION) == 1;
}

// server makes the context of a listener; 0, or why not.
inline int server(Context& to, pki::Bytes chain, std::size_t chain_n, pki::Bytes key,
                  std::size_t key_n) {
  const pki::Clean at_end;
  const pki::Chain all = pki::read_chain(chain, chain_n);
  const pki::Bio in(pki::fits(key_n) > 0 ? BIO_new_mem_buf(key, pki::fits(key_n)) : nullptr);
  const pki::Key k(in ? PEM_read_bio_PrivateKey(in.get(), nullptr, pki::no_password, nullptr)
                      : nullptr);
  if (!all) return pki::malformed;
  if (!k) return pki::bad_key;
  to.reset(SSL_CTX_new(TLS_server_method()));
  SSL_CTX* c = to.get();
  if (c == nullptr || !settle(c)) return pki::failed;
  if (X509_check_private_key(sk_X509_value(all.get(), 0), k.get()) != 1 ||
      SSL_CTX_use_certificate(c, sk_X509_value(all.get(), 0)) != 1 ||
      SSL_CTX_use_PrivateKey(c, k.get()) != 1)
    return pki::bad_key;
  for (int i = 1; i < sk_X509_num(all.get()); i++)
    if (SSL_CTX_add1_chain_cert(c, sk_X509_value(all.get(), i)) != 1) return pki::failed;
  return 0;
}

// client makes the context of a connection to a server; none when it cannot.
inline Context client(pki::Bytes roots, std::size_t roots_n) {
  pki::Store store = pki::read_roots(roots, roots_n);
  Context c(SSL_CTX_new(TLS_client_method()));
  if (!store || !c || !settle(c.get())) return nullptr;
  SSL_CTX_set_cert_store(c.get(), store.release());
  SSL_CTX_set_verify(c.get(), SSL_VERIFY_PEER, nullptr);
  return c;
}

// name has the session ask for a certificate of host.
inline bool name(SSL* s, const char* host) {
  if (!pki::expect(SSL_get0_param(s), host)) return false;
  // An address in numbers is not sent as a name.
  const bool number = X509_VERIFY_PARAM_get0_host(SSL_get0_param(s), 0) == nullptr;
  return number || SSL_set_tlsext_host_name(s, host) == 1;
}

}  // namespace sock::tls
#endif
