// What std.database.sql calls, and what the driver of a database is: a class for
// its connection and one for a prepared statement.
//
// A driver has a contract that uses std.database.sql, with a function that gives a
// sql.Db, made by bz::sql::connected. std.database.sqlite is one. Its functions
// return a Code, and never throw. Those of a connection, and prepare, step, reset and
// the end of a statement, are called one at a time, whatever tasks have statements of
// it. The rest of a statement's are not, and touch nothing but that statement.
#include <cerrno>
#include <memory>
#include <mutex>
#include <new>

namespace bz::sql {

// Of the same numbers as sql.SqlError. Failed is for the rest.
enum Code : int {
  ok = 0,
  failed = -1,
  denied = -2,
  busy = -3,
  no_memory = -4,
  read_only = -5,
  constraint = -6,
  mismatch = -7,
  too_big = -8,
  misuse = -9,
  range = -10,
  cant_open = -11,
  lost = -12,
  unsupported = -13,
};

struct Bytes {
  const unsigned char* ptr = nullptr;  // null for NULL
  std::size_t len = 0;

  std::string_view view() const noexcept { return {reinterpret_cast<const char*>(ptr), len}; }
};
inline Bytes of(std::string_view s) noexcept {
  return {reinterpret_cast<const unsigned char*>(s.data()), s.size()};
}

// One statement with its values, and the row it is at. Columns count from 0 and
// are asked for only when step gave a row that has them; values count from 1.
class Statement {
 public:
  Statement() = default;
  Statement(const Statement&) = delete;
  Statement& operator=(const Statement&) = delete;
  virtual ~Statement() = default;

  virtual Code bind_int(int at, std::int64_t x) noexcept = 0;
  virtual Code bind_float(int at, double x) noexcept = 0;
  // The bytes are the caller's, and gone after the call.
  virtual Code bind_text(int at, Bytes x) noexcept = 0;
  virtual Code bind_blob(int at, Bytes x) noexcept = 0;
  virtual Code bind_null(int at) noexcept = 0;

  // Sets row to whether there is one. After the last, and a failure, the next step
  // starts anew.
  virtual Code step(bool& row) noexcept = 0;
  virtual void reset() noexcept = 0;

  virtual int columns() noexcept = 0;
  virtual Bytes name(int at) noexcept = 0;
  virtual bool is_null(int at) noexcept = 0;
  virtual std::int64_t as_int(int at) noexcept = 0;
  virtual double as_float(int at) noexcept = 0;
  // Valid until the statement is used again.
  virtual Bytes as_bytes(int at) noexcept = 0;
};

class Connection {
 public:
  Connection() = default;
  Connection(const Connection&) = delete;
  Connection& operator=(const Connection&) = delete;
  virtual ~Connection() = default;

  // Any number of statements, without values.
  virtual Code exec(const char* sql) noexcept = 0;
  // One statement; null with a Code when it is none.
  virtual Statement* prepare(Bytes sql, Code& code) noexcept = 0;
  virtual std::int64_t changes() noexcept = 0;
  // The key the last insert was given, where the database tells.
  virtual Code last_id(std::int64_t& id) noexcept = 0;
  // The words for the last failure.
  virtual std::string_view message() noexcept = 0;

  virtual Code begin() noexcept { return exec("begin"); }
  virtual Code commit() noexcept { return exec("commit"); }
  virtual Code rollback() noexcept { return exec("rollback"); }

 private:
  friend class Shared;
  std::mutex mu_;
  bool in_tx_ = false;
};

// Shared holds a connection: it is closed with the last that does, so that a
// statement or a transaction may outlive the database it is of. Only lock gives
// the connection, to one caller at a time.
class Shared {
 public:
  explicit Shared(Connection* c) : c_(c) {}

  struct Locked {
    std::unique_lock<std::mutex> held;
    Connection* c;
    bool& in_tx;
    Connection* operator->() const noexcept { return c; }
  };
  Locked lock() const noexcept {
    return {std::unique_lock<std::mutex>(c_->mu_), c_.get(), c_->in_tx_};
  }

 private:
  std::shared_ptr<Connection> c_;
};

struct Db {
  Shared conn;
};

struct Stmt {
  Stmt(const Shared& c, Statement* s) noexcept : conn(c), own(s) {}
  Stmt(const Stmt&) = delete;
  Stmt& operator=(const Stmt&) = delete;
  ~Stmt() {
    const auto held = conn.lock();
    delete own;
  }
  bool here(int at) const noexcept { return row && at < own->columns(); }

  Shared conn;
  Statement* own;
  bool row = false;
};

struct Tx {
  Shared conn;
};

// none is a failure where a pointer is the result.
template <class P>
P* none(int code) noexcept {
  errno = code;
  return nullptr;
}

template <class T>
void drop(T* x) noexcept {
  delete x;
}

// connected makes the Db of a connection that a driver opened, and owns it.
inline Db* connected(Connection* c) noexcept {
  if (c == nullptr) return none<Db>(no_memory);
  try {
    const Shared held(c);  // before the room for a Db, so that c is closed without it
    return new Db{held};
  } catch (const std::bad_alloc&) {
    return none<Db>(no_memory);
  }
}

inline int exec(Db* db, const char* sql) noexcept { return db->conn.lock()->exec(sql); }

inline Stmt* prepare(Db* db, const unsigned char* sql, std::size_t n) noexcept {
  Code code = failed;
  Statement* s = db->conn.lock()->prepare({sql, n}, code);
  if (s == nullptr) return none<Stmt>(code == ok ? failed : code);
  Stmt* out = new (std::nothrow) Stmt(db->conn, s);
  if (out != nullptr) return out;
  const auto held = db->conn.lock();
  delete s;
  return none<Stmt>(no_memory);
}

// part copies what fits of the bytes from `from` on.
inline std::size_t part(Bytes all, std::size_t from, unsigned char* to, std::size_t cap) noexcept {
  if (all.ptr == nullptr || from >= all.len) return 0;
  const std::size_t n = std::min(cap, all.len - from);
  std::memcpy(to, all.ptr + from, n);
  return n;
}

inline std::size_t message(Db* db, unsigned char* to, std::size_t cap) noexcept {
  const auto c = db->conn.lock();
  return part(of(c->message()), 0, to, cap);
}

inline std::int64_t changes(Db* db) noexcept { return db->conn.lock()->changes(); }

inline int last_id(Db* db, std::int64_t* id) noexcept { return db->conn.lock()->last_id(*id); }

inline Tx* begin(Db* db) noexcept {
  Tx* tx = new (std::nothrow) Tx{db->conn};
  if (tx == nullptr) return none<Tx>(no_memory);
  const auto c = db->conn.lock();
  const Code code = c.in_tx ? misuse : c->begin();
  if (code == ok) {
    c.in_tx = true;
    return tx;
  }
  delete tx;
  return none<Tx>(code);
}

// undo is the release of a Tx: one that was not committed changed nothing.
inline void undo(Tx* tx) noexcept {
  {
    const auto c = tx->conn.lock();
    (void)c->rollback();
    c.in_tx = false;
  }
  delete tx;
}

inline int commit(Tx* tx) noexcept {
  Code code = ok;
  {
    const auto c = tx->conn.lock();
    code = c->commit();
    if (code != ok) (void)c->rollback();
    c.in_tx = false;
  }
  delete tx;
  return code;
}

// step gives 1 for a row and 0 at the end.
inline int step(Stmt* s) noexcept {
  const auto held = s->conn.lock();
  s->row = false;
  bool row = false;
  const Code code = s->own->step(row);
  if (code != ok) return std::min<int>(code, failed);
  s->row = row;
  return row ? 1 : 0;
}

inline void reset(Stmt* s) noexcept {
  const auto held = s->conn.lock();
  s->row = false;
  s->own->reset();
}

inline Bytes bytes(Stmt* s, int at) noexcept {
  return s->here(at) ? s->own->as_bytes(at) : Bytes{};
}

inline std::size_t read(Stmt* s, int at, std::size_t from, unsigned char* to,
                        std::size_t cap) noexcept {
  return part(bytes(s, at), from, to, cap);
}

// fits says whether a Text of `cap` bytes can be made of s through a C string.
inline Code fits(std::string_view s, std::size_t cap) noexcept {
  if (s.size() > cap) return too_big;
  return valid_utf8(s) && s.find('\0') == s.npos ? ok : mismatch;
}

// c_string is b as a C string, which the caller copies at once.
template <std::size_t N>
const char* c_string(Bytes b) noexcept {
  static thread_local char out[N + 1];
  const Code code = fits(b.view(), N);
  if (code != ok) return none<const char>(code);
  if (b.len != 0) std::memcpy(out, b.ptr, b.len);
  out[b.len] = '\0';
  return out;
}

template <std::size_t N>
const char* c_text(Stmt* s, int at) noexcept {
  if (!s->here(at) || s->own->is_null(at)) return none<const char>(mismatch);
  return c_string<N>(s->own->as_bytes(at));
}

template <std::size_t N>
const char* c_name(Stmt* s, int at) noexcept {
  return at < s->own->columns() ? c_string<N>(s->own->name(at)) : none<const char>(range);
}

}  // namespace bz::sql
