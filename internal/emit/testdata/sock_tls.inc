// The orders of sock.cpp for sockets that speak TLS: T1 to T8 of docs/light-network.md.
// The other side is OpenSSL on a socket that blocks, with a certificate made here.

struct Papers {
  std::string chain;
  std::string key;
};

std::string text(BIO* b) {
  char* p = nullptr;
  const long n = BIO_get_mem_data(b, &p);
  return {p, static_cast<std::size_t>(n)};
}

// papers makes a key and a certificate of 127.0.0.1 that it signs itself.
Papers papers() {
  EVP_PKEY* key = EVP_EC_gen("P-256");
  X509* x = X509_new();
  X509_set_version(x, 2);
  ASN1_INTEGER_set(X509_get_serialNumber(x), 1);
  X509_gmtime_adj(X509_getm_notBefore(x), -3600);
  X509_gmtime_adj(X509_getm_notAfter(x), 86400);
  X509_set_pubkey(x, key);
  X509_NAME* name = X509_NAME_new();
  X509_NAME_add_entry_by_txt(name, "CN", MBSTRING_ASC,
                             reinterpret_cast<const unsigned char*>("test"), -1, -1, 0);
  X509_set_subject_name(x, name);
  X509_set_issuer_name(x, name);
  X509_NAME_free(name);
  for (const auto& [id, v] : {std::pair{NID_subject_alt_name, "IP:127.0.0.1"},
                              std::pair{NID_basic_constraints, "critical,CA:TRUE"}}) {
    X509_EXTENSION* e = X509V3_EXT_conf_nid(nullptr, nullptr, id, v);
    check(e != nullptr && X509_add_ext(x, e, -1) == 1, "no extension");
    X509_EXTENSION_free(e);
  }
  check(X509_sign(x, key, EVP_sha256()) > 0, "no certificate");
  BIO* a = BIO_new(BIO_s_mem());
  BIO* b = BIO_new(BIO_s_mem());
  PEM_write_bio_X509(a, x);
  PEM_write_bio_PrivateKey(b, key, nullptr, nullptr, 0, nullptr, nullptr);
  Papers p{.chain = text(a), .key = text(b)};
  BIO_free(a);
  BIO_free(b);
  X509_free(x);
  EVP_PKEY_free(key);
  return p;
}
const Papers& mine() {
  static const Papers p = papers();
  return p;
}
bz::pki::Bytes raw(const std::string& s) { return reinterpret_cast<bz::pki::Bytes>(s.data()); }

void secure(Listener_ l) {
  const Papers& p = mine();
  check(sock::tls::serve(l, raw(p.chain), p.chain.size(), raw(p.key), p.key.size()) == 0,
        "no TLS on the listener");
}

// Far is the other side.
struct Far {
  int s;
  SSL* ssl;
  explicit Far(int fd) : s(fd) {
    static SSL_CTX* const c = SSL_CTX_new(TLS_client_method());
    ssl = SSL_new(c);
    SSL_set_fd(ssl, fd);
    SSL_set_connect_state(ssl);
  }
  Far(const Far&) = delete;
  Far& operator=(const Far&) = delete;
  ~Far() { SSL_free(ssl); }
  void greet() const { check(SSL_do_handshake(ssl) == 1, "the client's handshake"); }
  int give(const std::uint8_t* from, std::size_t n) const {
    return SSL_write(ssl, from, static_cast<int>(n));
  }
  int take(std::uint8_t* to, std::size_t n) const { return SSL_read(ssl, to, static_cast<int>(n)); }
  void say(char c) const {
    check(give(reinterpret_cast<const std::uint8_t*>(&c), 1) == 1, "a client cannot send");
  }
  void finish() const { SSL_shutdown(ssl); }
  void close() const { ::close(s); }
  // hears wants n bytes, numbered from `from`.
  void hears(std::size_t n, std::size_t from = 0) const {
    std::uint8_t buf[4096];
    for (const std::size_t to = from + n; from < to;) {
      const int r = take(buf, std::min(to - from, sizeof buf));
      check(r > 0, "bytes do not come");
      for (int i = 0; i < r; ++i)
        check(buf[i] == static_cast<std::uint8_t>(from++ % 251), "a wrong byte");
    }
  }
  // ends wants a goodbye, and soon.
  void ends() const {
    const auto from = Clock::now();
    std::uint8_t c = 0;
    const int r = take(&c, 1);
    check(r <= 0 && SSL_get_error(ssl, r) == SSL_ERROR_ZERO_RETURN, "no goodbye");
    check(Clock::now() - from < 2s, "the goodbye comes late");
  }
};

struct Two {
  std::unique_ptr<Far> far;
  Conn_ near{};
};
// strangers has a connection whose handshake has not begun.
Two strangers(Listener_ l) {
  secure(l);
  const Pair p = join(l);
  return {.far = std::make_unique<Far>(p.far), .near = p.near};
}
// friends has one whose handshake is over, with nothing left to come.
Two friends(Listener_ l) {
  Two t = strangers(l);
  Reader r(t.near, long_ms);
  t.far->greet();
  t.far->say('h');
  got(r.end(), 'h', "the first read");
  check(sock::tls::version(t.near) == 13, "the version");
  return t;
}
void part_with(const Two& t) {
  t.far->close();
  sock::drop(t.near);
}

// numbered has the bytes that Far.hears wants.
const std::vector<std::uint8_t>& numbered() {
  static const auto v = [] {
    std::vector<std::uint8_t> all(std::size_t{1} << 25U);
    for (std::size_t i = 0; i < all.size(); ++i) all[i] = static_cast<std::uint8_t>(i % 251);
    return all;
  }();
  return v;
}
struct Wrote {
  bz::Res<std::uint32_t, NetError_> r;
  Clock::duration took{};
};
Wrote put(Conn_ c, std::size_t from, std::size_t n, std::uint32_t ms) {
  Wrote w;
  const auto at = Clock::now();
  w.r = sock::go(sock::Writing<std::uint32_t>(c, numbered().data() + from, n), {ms});
  w.took = Clock::now() - at;
  return w;
}
// Writes is put by a light task.
struct Writes : light::Frame {
  Conn_ c;
  std::size_t from, n;
  Wrote* to;
  std::atomic<bool>* ended;
  Clock::time_point at;
  sock::Writing<std::uint32_t> st;
  Writes(Frame* up, Conn_ a, std::size_t f, std::size_t m, Wrote* w, std::atomic<bool>* e)
      : Frame(up, &run_, nowhere), c(a), from(f), n(m), to(w), ended(e) {}
  static bool run_(Frame* f) {
    auto* h = static_cast<Writes*>(f);
    if (h->s == 0) {
      light::until(h, long_ms);
      h->at = Clock::now();
      h->st = sock::Writing<std::uint32_t>(h->c, numbered().data() + h->from, h->n);
      h->s = 1;
    }
    if (!light::socket(h, h->st)) return false;
    h->to->r = h->st.end();
    h->to->took = Clock::now() - h->at;
    *h->ended = true;
    return true;
  }
};
struct Writer {
  Wrote got;
  std::atomic<bool> ended = false;
  bz::Task task{};
  std::thread t;
  Writer(Conn_ c, std::size_t from, std::size_t n) {
    if (as_light)
      task = go<Writes>(c, from, n, &got, &ended);
    else
      t = std::thread([this, c, from, n] {
        got = put(c, from, n, long_ms);
        ended = true;
      });
  }
  std::size_t end() {
    if (as_light)
      join(task);
    else
      t.join();
    check(got.r.ok(), "a write failed");
    check(got.took < 6s, "a write waited for its deadline");
    return got.r.v;
  }
};
bool owes(Conn_ c) {
  const std::scoped_lock g(slot(c).m);
  return slot(c).owed;
}
// fill writes until nothing more is taken, for a while: the system may find more room
// a little later, and take even what the session still had. It gives how much that was
// in all.
std::size_t fill(Conn_ c, std::size_t from = 0) {
  for (int full = 0; full < 10 || !owes(c);) {
    const Wrote w = put(c, from, 60000, 0);
    if (w.r.ok()) {
      from += w.r.v;
      full = 0;
      continue;
    }
    check(w.r.e == NetError_::Wait_, "a write failed");
    ++full;
    std::this_thread::sleep_for(2ms);
  }
  return from;
}
// stuck starts a write of 100 bytes from n on, and gives it once it waits as told. The
// system may have room for a few bytes when it was full: then the next write is to wait.
template <class F>
std::unique_ptr<Writer> stuck(Conn_ c, std::size_t& n, F waits) {
  for (;;) {
    auto w = std::make_unique<Writer>(c, n, 100);
    await([&] { return waits() || w->ended.load(); }, "a write does not wait");
    if (!w->ended) return w;
    check(w->end() == 100, "a write that did not wait");
    n += 100;
  }
}
// drained waits until the client has read all that was sent to it.
void drained(const Far& far) {
  int still = 0;
  await(
      [&] {
        int left = 0;
        ::ioctl(far.s, FIONREAD, &left);
        still = left == 0 ? still + 1 : 0;
        std::this_thread::sleep_for(1ms);
        return still == 20;
      },
      "the client does not read");
}
bool out_waits(Conn_ c) {
  const std::scoped_lock g(slot(c).m);
  return slot(c).out.who.w != nullptr;
}

// hello is what a client says first.
std::string hello() {
  static SSL_CTX* const c = SSL_CTX_new(TLS_client_method());
  SSL* s = SSL_new(c);
  BIO* in = BIO_new(BIO_s_mem());
  BIO_set_mem_eof_return(in, -1);
  BIO* out = BIO_new(BIO_s_mem());
  SSL_set_bio(s, in, out);
  SSL_set_connect_state(s);
  SSL_do_handshake(s);
  std::string t = text(out);
  SSL_free(s);
  return t;
}
void send_raw(int s, const std::string& t, std::size_t from, std::size_t to) {
  check(sock::send_some(s, reinterpret_cast<const unsigned char*>(t.data()) + from, to - from) ==
            static_cast<ssize_t>(to - from),
        "a client cannot send");
}

const Order orders[] = {
    {"T1 bytes that OpenSSL holds are read before anyone sleeps",
     [](Listener_ l) {
       const Two t = friends(l);
       Reader first(t.near, long_ms);
       await([&] { return waits(t.near); }, "a read does not wait");
       check(t.far->give(numbered().data(), 10000) == 10000, "a client cannot send");
       std::size_t n = first.end().b.len;
       while (n < 10000) {
         quiet();
         const Read r = read(t.near, long_ms);
         check(r.r.ok() && r.took < 2s, "T1: a read sleeps on bytes that are there");
         check(r.b.data[0] == static_cast<std::uint8_t>(n % 251), "T1: a wrong byte");
         n += r.b.len;
       }
       check(n == 10000, "T1: too many");
       part_with(t);
     },
     1},
    {"T1 ready sees the bytes that OpenSSL holds",
     [](Listener_ l) {
       const Two t = friends(l);
       check(t.far->give(numbered().data(), 5000) == 5000, "a client cannot send");
       check(read(t.near, long_ms).b.len == 4096, "T1: the first");
       quiet();
       const auto from = Clock::now();
       check(ready(t.near, long_ms) && Clock::now() - from < 2s, "T1: ready");
       check(read(t.near, long_ms).b.len == 904, "T1: the rest");
       part_with(t);
     }},
    {"T1 a select sees the bytes that OpenSSL holds, and waits when there are none",
     [](Listener_ l) {
       const Two t = friends(l);
       check(t.far->give(numbered().data(), 5000) == 5000, "a client cannot send");
       check(read(t.near, long_ms).b.len == 4096, "T1: the first");
       quiet();
       check(Picker(numbers(), t.near, 0).end() == 2, "T1: the select");
       check(read(t.near, 0).b.len == 904, "T1: the rest");
       Picker s(numbers(), t.near, long_ms);
       await([&] { return waits(t.near); }, "a select does not wait");
       t.far->say('a');
       check(s.end() == 2, "T1: the select that waited");
       got(read(t.near, 0), 'a', "T1: the byte");
       part_with(t);
     },
     1},
    {"T2 a write takes from the socket what a read is about to wait for",
     [](Listener_ l) {
       const Two t = strangers(l);
       const int how = ::fcntl(t.far->s, F_GETFL);
       ::fcntl(t.far->s, F_SETFL, how | O_NONBLOCK);
       check(SSL_do_handshake(t.far->ssl) != 1, "T2: the client's hello");
       ::fcntl(t.far->s, F_SETFL, how);
       fails(read(t.near, 50), NetError_::Wait_, "T2: the answer");
       gate.set("arm");
       Reader r(t.near, long_ms);
       gate.arrived();
       pause();  // nobody tells of anything any more, but for once
       const auto sent = [&] { return BIO_number_written(SSL_get_wbio(t.far->ssl)); };
       const std::uint64_t before = sent();
       t.far->greet();
       t.far->say('a');
       await(
           [&] {
             int here = 0;
             ::ioctl(slot(t.near).s, FIONREAD, &here);
             return static_cast<std::uint64_t>(here) == sent() - before;
           },
           "T2: it does not come");
       sock::ask(t.near.slot % sock::sources().n);
       std::size_t n = 0;
       await(
           [&] {
             const Wrote w = put(t.near, 0, 100, 0);
             if (w.r.ok()) n = w.r.v;
             return w.r.ok();
           },
           "T2: no write");
       gate.open = true;
       got(r.end(), 'a', "T2");
       resume();
       t.far->hears(n);
       part_with(t);
     },
     1},
    // OpenSSL 3.6 and 4.1 read no further than a write needs, which leaves the mark at
    // Try. One that reads ahead there takes the next bytes too, as this peek does.
    {"T2 another call has OpenSSL read ahead what a read is about to wait for",
     [](Listener_ l) {
       const Two t = friends(l);
       fails(read(t.near, 20), NetError_::Wait_, "T2: nothing is there");
       gate.set("arm");
       Reader r(t.near, long_ms);
       gate.arrived();
       pause();
       t.far->say('a');
       std::this_thread::sleep_for(5ms);
       sock::ask(t.near.slot % sock::sources().n);
       {
         sock::Tls& x = *slot(t.near).tls;
         const std::scoped_lock g(x.m);
         char c = 0;
         std::size_t n = 0;
         check(SSL_peek_ex(x.session.get(), &c, 1, &n) == 1 && c == 'a', "T2: the peek");
       }
       check(mark(t.near) == sock::Mark::Dry, "T2: the mark tells of it");
       gate.open = true;
       got(r.end(), 'a', "T2");
       resume();
       part_with(t);
     },
     1},
    {"T3 what a write left is sent though nobody calls any more",
     [](Listener_ l) {
       const Two t = friends(l);
       const std::size_t n = fill(t.near);
       check(owes(t.near), "T3: all was sent");
       t.far->hears(n);
       await([&] { return !owes(t.near); }, "T3: it still owes");
       part_with(t);
     }},
    {"T3 a write leaves more as the one who sent ends",
     [](Listener_ l) {
       const Two t = friends(l);
       std::size_t n = fill(t.near);
       const std::size_t heard = n;
       pause();
       // One asks the source and sends; one who sleeps there finds the next event.
       const std::uint32_t k = t.near.slot % sock::sources().n;
       gate.set("sent");
       std::thread asks([&] {
         while (!gate.here.load()) sock::ask(k);
       });
       t.far->hears(n);
       gate.arrived();
       n = fill(t.near, n);
       check(owes(t.near), "T3: all was sent");
       std::thread far([&] { t.far->hears(n - heard, heard); });
       drained(*t.far);  // no event comes after this one
       await(
           [&] {
             check(!sock::sources().all[k].taken.exchange(true), "T3: someone sleeps there");
             sock::sleep(k, sock::now_ms() + 5);
             sock::leave(k);
             const std::scoped_lock g(slot(t.near).m);
             return slot(t.near).out.mark != sock::Mark::Dry;
           },
           "T3: no event");
       gate.open = true;
       asks.join();
       resume();
       far.join();
       part_with(t);
     }},
    {"T4 the source sends all as a write goes to sleep for that",
     [](Listener_ l) {
       const Two t = friends(l);
       std::size_t n = fill(t.near);
       gate.set("arm");
       const auto w = stuck(t.near, n, [] { return gate.here.load(); });
       pause();
       t.far->hears(n - (1U << 16U));
       std::thread far([&] { t.far->hears(1U << 16U, n - (1U << 16U)); });
       await(
           [&] {
             sock::ask(t.near.slot % sock::sources().n);
             return !owes(t.near);
           },
           "T4: it still owes");
       far.join();
       gate.open = true;  // and nobody tells of anything any more
       check(w->end() == 100, "T4: the write");
       resume();
       t.far->hears(100, n);
       part_with(t);
     },
     1},
    {"T4 a read sends what a write waits for",
     [](Listener_ l) {
       const Two t = friends(l);
       std::size_t n = fill(t.near);
       const auto w = stuck(t.near, n, [&] { return out_waits(t.near); });
       pause();
       std::thread far([&] { t.far->hears(n + 100); });
       await(
           [&] {
             fails(read(t.near, 0), NetError_::Wait_, "T4: the read");
             return !owes(t.near);
           },
           "T4: it still owes");
       check(w->end() == 100, "T4: the write");
       far.join();
       resume();
       part_with(t);
     },
     1},
    {"T5 a close during a handshake",
     [](Listener_ l) {
       const Two t = strangers(l);
       const std::string h = hello();
       Reader r(t.near, long_ms);
       send_raw(t.far->s, h, 0, h.size());
       char c = 0;
       check(::recv(t.far->s, &c, 1, 0) == 1, "no answer to a hello");
       await([&] { return waits(t.near); }, "a read does not wait");
       check(sock::close(t.near).ok(), "T5: close");
       fails(r.end(), NetError_::Stale_, "T5: the reader");
       t.far->close();
     },
     1},
    {"T5 a close while a handshake calculates",
     [](Listener_ l) {
       const Two t = strangers(l);
       const std::string h = hello();
       gate.set("pulled");
       Reader r(t.near, long_ms);
       gate.arrived();
       check(sock::close(t.near).ok(), "T5: close");
       std::this_thread::sleep_for(5ms);
       gate.open = true;
       fails(r.end(), NetError_::Stale_, "T5: the reader");
       t.far->close();
     },
     1},
    {"T5 a close while the source sends for the connection",
     [](Listener_ l) {
       const Two t = friends(l);
       const std::size_t n = fill(t.near);
       gate.set("post");
       std::thread far([&] {
         t.far->hears(n);
         t.far->ends();
       });
       gate.arrived();
       check(sock::close(t.near).ok(), "T5: close");
       {
         const std::scoped_lock g(slot(t.near).m);
         check(slot(t.near).kind == sock::Kind::Shut && slot(t.near).tls, "T5: it ended at once");
       }
       gate.open = true;
       far.join();
       t.far->close();
     }},
    {"T6 the deadline passes in the middle of a handshake",
     [](Listener_ l) {
       const Two t = strangers(l);
       fails(read(t.near, 20), NetError_::Wait_, "T6: before it");
       // The client's messages arrive in two halves each, with a deadline between.
       int ends[2];
       check(::socketpair(AF_UNIX, SOCK_STREAM, 0, ends) == 0, "no pair");
       SSL_set_fd(t.far->ssl, ends[0]);
       std::thread far([&] {
         t.far->greet();
         t.far->say('a');
       });
       std::atomic<bool> over = false;
       std::thread back([&] {
         char b[4096];
         for (ssize_t r = 0; (r = ::recv(t.far->s, b, sizeof b, 0)) > 0;)
           check(::send(ends[1], b, static_cast<std::size_t>(r), 0) == r, "no way back");
         over = true;
       });
       Read r;
       for (int k = 0;; ++k) {
         char b[4096];
         const ssize_t m = ::recv(ends[1], b, sizeof b, 0);
         check(m > 0, "T6: the client stopped");
         const std::string part(b, static_cast<std::size_t>(m));
         send_raw(t.far->s, part, 0, part.size() / 2);
         fails(read(t.near, 20), NetError_::Wait_, "T6: in the middle");
         send_raw(t.far->s, part, part.size() / 2, part.size());
         r = read(t.near, 100);
         if (r.r.ok()) break;
         check(r.r.e == NetError_::Wait_ && k < 8, "T6: the handshake");
       }
       got(r, 'a', "T6");
       far.join();
       sock::drop(t.near);
       back.join();
       ::close(ends[0]);
       ::close(ends[1]);
       t.far->close();
     }},
    {"T6 connect gives up in time when the other side is silent",
     [](Listener_ l) {
       const Conn_ c = sock::connect("127.0.0.1", sock::port(l).val()).val();
       const auto from = Clock::now();
       check(sock::tls::connect(c, "127.0.0.1", raw(mine().chain), mine().chain.size(), 50) ==
                 bz::pki::timeout,
             "T6: it is no Timeout");
       const auto took = Clock::now() - from;
       check(took >= 49ms && took < 2s, "T6: not in its time");
       sock::drop(sock::accept(l, {long_ms}).val());
       sock::drop(c);
     }},
    {"T7 a close while the other side takes nothing, which then reads all",
     [](Listener_ l) {
       const Two t = friends(l);
       const std::size_t n = fill(t.near);
       const auto from = Clock::now();
       check(sock::close(t.near).ok() && Clock::now() - from < 1s, "T7: the close waits");
       quiet();
       t.far->hears(n);
       t.far->ends();
       t.far->close();
     }},
    {"T7 a close while the other side takes nothing, and never does",
     [](Listener_ l) {
       for (bool waited = false; !waited;) {
         const Two t = friends(l);
         fill(t.near);
         check(sock::close(t.near).ok(), "T7: close");
         {
           const std::scoped_lock g(sock::table().m);
           sock::Slot& sl = slot(t.near);
           // Not when the system took the last of it after all.
           waited = sl.lined && sl.line == 1;
           if (waited) {
             const std::uint64_t left = sl.until - sock::now_ms();
             check(left > 8000 && left <= 10000, "T7: not ten seconds");
             sl.until = sock::now_ms() + 50;  // the test does not wait for them
             sock::table().soonest.store(sl.until);
           }
         }
         if (waited) {
           for (std::uint32_t k = 0; k < sock::sources().n; ++k)
             if (sock::sources().all[k].taken.load()) sock::rouse(k);
           all_free_but(l);
         }
         t.far->close();
         all_free_but(l);
       }
     }},
    {"T8 a write is not held up by a read that waits",
     [](Listener_ l) {
       const Two t = friends(l);
       Reader r(t.near, long_ms);
       await([&] { return waits(t.near); }, "a read does not wait");
       for (std::size_t k = 0; k < 20; ++k) {
         const Wrote w = put(t.near, k, 1, long_ms);
         check(w.r.ok(), "T8: the write");  // before the read's deadline, or that gets nothing
         t.far->hears(1, k);
       }
       fails(read(t.near, long_ms), NetError_::Invalid_, "T8: a second reader");
       t.far->say('a');
       got(r.end(), 'a', "T8: the read");
       part_with(t);
     },
     1},
    {"T9 a write waits for what a handshake has to read",
     [](Listener_ l) {
       const Two t = strangers(l);
       Writer w(t.near, 0, 100);
       await([&] { return out_waits(t.near); }, "a write does not wait");
       t.far->greet();
       check(w.end() == 100, "T9: the write");
       t.far->hears(100);
       part_with(t);
     },
     1},
    {"T9 a read and a write both wait for a handshake",
     [](Listener_ l) {
       const Two t = strangers(l);
       Reader r(t.near, long_ms);
       Writer w(t.near, 0, 100);
       await([&] { return waits(t.near) && out_waits(t.near); }, "they do not wait");
       t.far->greet();
       check(w.end() == 100, "T9: the write");
       t.far->hears(100);
       t.far->say('a');
       got(r.end(), 'a', "T9: the read");
       part_with(t);
     },
     1},
    {"T9 a read waits until its answers are taken",
     [](Listener_ l) {
       const Two t = friends(l);
       // The client asks for new keys again and again, and only then is the line filled, so
       // that no answer can be sent. The other way round, Linux 7 no longer hears a client
       // that has no room.
       const int room = 1 << 20;
       option(slot(t.near).s, SOL_SOCKET, SO_RCVBUF, &room, sizeof room);
       // Told how much it may hold, the system was seen to take 100 KB more later, and the
       // runtime keeps 64: 12000 answers of 27 bytes are twice both.
       const int less = 1 << 16;
       option(slot(t.near).s, SOL_SOCKET, SO_SNDBUF, &less, sizeof less);
       for (int k = 0; k < 12000; ++k) {
         SSL_key_update(t.far->ssl, SSL_KEY_UPDATE_REQUESTED);
         t.far->say('k');
       }
       const std::size_t n = fill(t.near);
       const auto waits_to = [&](sock::For what) {
         const std::scoped_lock g(slot(t.near).m);
         return slot(t.near).in.who.w != nullptr && slot(t.near).in.what == what;
       };
       std::atomic<bool> done = false;
       std::atomic<bool> ended = false;
       std::thread reads([&] {
         while (!done) {
           const Read r = read(t.near, long_ms);
           check(r.r.ok() && r.took < 7s, "T9: the read");
         }
         ended = true;
       });
       await([&] { return waits_to(sock::For::Out); }, "T9: the read never waits to write", 30s);
       // It takes the answers as it reads, for as long as there are requests to answer.
       t.far->hears(n);
       const timeval most{.tv_sec = 0, .tv_usec = 10000};
       option(t.far->s, SOL_SOCKET, SO_RCVTIMEO, &most, sizeof most);
       done = true;
       while (!ended) {
         std::uint8_t c = 0;
         t.far->take(&c, 1);
         if (waits_to(sock::For::In)) t.far->say('e');
       }
       reads.join();
       part_with(t);
     }},
    {"the end with a goodbye and without",
     [](Listener_ l) {
       const Two a = friends(l);
       a.far->say('a');
       a.far->finish();
       a.far->close();
       got(read(a.near, long_ms), 'a', "the last byte");
       fails(read(a.near, long_ms), NetError_::Closed_, "a goodbye");
       fails(read(a.near, long_ms), NetError_::Closed_, "a goodbye, again");
       sock::drop(a.near);
       const Two b = friends(l);
       b.far->say('b');
       ::shutdown(b.far->s, SHUT_WR);
       got(read(b.near, long_ms), 'b', "the last byte");
       fails(read(b.near, long_ms), NetError_::Failed_, "a line that was cut");
       part_with(b);
     }},
    {"what was written last comes, and the goodbye",
     [](Listener_ l) {
       const Two t = friends(l);
       check(put(t.near, 0, 100, long_ms).r.v == 100, "the write");
       sock::drop(t.near);
       t.far->hears(100);
       t.far->ends();
       t.far->close();
     }},
    {"both ends are ours",
     [](Listener_ l) {
       secure(l);
       const auto dial = [&] { return sock::connect("127.0.0.1", sock::port(l).val()).val(); };
       const auto greet = [&](Conn_ c, const char* host, const std::string& roots) {
         return sock::tls::connect(c, host, raw(roots), roots.size(), long_ms);
       };
       const Conn_ c = dial();
       const Conn_ d = sock::accept(l, {long_ms}).val();
       check(sock::tls::version(d) == 0, "the version before");
       Reader r(d, long_ms);
       check(greet(c, "127.0.0.1", mine().chain) == 0, "a good certificate");
       check(greet(c, "127.0.0.1", mine().chain) == bz::pki::failed, "twice");
       check(put(c, 'a', 1, long_ms).r.ok(), "the write");
       got(r.end(), 'a', "the read");
       sock::drop(c);
       fails(read(d, long_ms), NetError_::Closed_, "the goodbye");
       sock::drop(d);
       const std::string other = papers().chain;
       for (const auto& [host, roots, want] :
            {std::tuple{"127.0.0.1", &other, bz::pki::untrusted},
             std::tuple{"127.0.0.2", &mine().chain, bz::pki::wrong_name}}) {
         const Conn_ e = dial();
         const Conn_ f = sock::accept(l, {long_ms}).val();
         Reader w(f, long_ms);
         check(greet(e, host, *roots) == want, "a bad certificate");
         fails(w.end(), NetError_::Failed_, "the refusal");
         sock::drop(e);
         sock::drop(f);
       }
     },
     1},
};
