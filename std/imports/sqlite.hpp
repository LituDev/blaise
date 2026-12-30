// What std.database.sqlite calls. A failure is SQLite's code, negative; it goes
// through errno where a pointer is the result.
#include <sqlite3.h>

namespace bz::sqlite {

inline int fail(int code) noexcept { return -(code & 0xff); }

template <class P>
P* none(int code) noexcept {
  return sql::none<P>(fail(code));
}

inline sqlite3* open(const char* path, int flags) noexcept {
  sqlite3* db = nullptr;
  // One that several tasks may have, each with its statements.
  const int code = sqlite3_open_v2(path, &db, flags | SQLITE_OPEN_FULLMUTEX, nullptr);
  if (code == SQLITE_OK) return db;
  sqlite3_close_v2(db);
  return none<sqlite3>(code);
}

inline int exec(sqlite3* db, const char* sql) noexcept {
  return fail(sqlite3_exec(db, sql, nullptr, nullptr, nullptr));
}

// prepare takes one statement: another after it would never run, unseen.
inline sqlite3_stmt* prepare(sqlite3* db, const unsigned char* sql, std::size_t n) noexcept {
  if (n > 1000000) return none<sqlite3_stmt>(SQLITE_TOOBIG);
  const char* from = reinterpret_cast<const char*>(sql);
  const char* rest = nullptr;
  sqlite3_stmt* s = nullptr;
  const int code = sqlite3_prepare_v2(db, from, static_cast<int>(n), &s, &rest);
  if (code != SQLITE_OK) return none<sqlite3_stmt>(code);
  for (; s != nullptr && rest != from + n; ++rest) {
    if (*rest != ' ' && *rest != '\n' && *rest != '\r' && *rest != '\t' && *rest != ';') {
      sqlite3_finalize(s);
      return none<sqlite3_stmt>(SQLITE_MISUSE);
    }
  }
  return s != nullptr ? s : none<sqlite3_stmt>(SQLITE_MISUSE);
}

// step gives 1 for a row and 0 at the end. After the last row, and a failure, the
// statement is made ready for the next run: values can be bound again.
inline int step(sqlite3_stmt* s) noexcept {
  const int code = sqlite3_step(s);
  if (code == SQLITE_ROW) return 1;
  sqlite3_reset(s);  // it gives the same failure again, and keeps the words for it
  return code == SQLITE_DONE ? 0 : fail(code);
}

// here says whether there is a row, with a column `at`: of another SQLite says
// that what it gives is undefined.
inline bool here(sqlite3_stmt* s, int at) noexcept { return at < sqlite3_data_count(s); }

inline sql::Bytes bytes(sqlite3_stmt* s, int at) noexcept {
  if (!here(s, at)) return {};
  // In this order, or the length may be of another encoding.
  const void* p = sqlite3_column_blob(s, at);
  if (p == nullptr) return {};  // it is NULL, empty, or there was no memory for it
  return {static_cast<const unsigned char*>(p),
          static_cast<std::size_t>(sqlite3_column_bytes(s, at))};
}

// text is a column as a C string of at most `most` bytes, or null.
template <std::size_t N>
const char* text(sqlite3_stmt* s, int at) noexcept {
  if (!here(s, at)) return none<const char>(SQLITE_MISMATCH);
  const auto* p = reinterpret_cast<const char*>(sqlite3_column_text(s, at));
  if (p == nullptr) return none<const char>(SQLITE_MISMATCH);  // it is NULL
  const sql::Code code = sql::fits({p, static_cast<std::size_t>(sqlite3_column_bytes(s, at))}, N);
  if (code != sql::ok) {
    return none<const char>(code == sql::too_big ? SQLITE_TOOBIG : SQLITE_MISMATCH);
  }
  return p;
}

// The driver of std.database.sql.

inline sql::Code general(int code) noexcept {
  switch (code & 0xff) {
    case SQLITE_OK: return sql::ok;
    case SQLITE_PERM:
    case SQLITE_AUTH: return sql::denied;
    case SQLITE_BUSY:
    case SQLITE_LOCKED: return sql::busy;
    case SQLITE_NOMEM: return sql::no_memory;
    case SQLITE_READONLY: return sql::read_only;
    case SQLITE_CONSTRAINT: return sql::constraint;
    case SQLITE_MISMATCH: return sql::mismatch;
    case SQLITE_TOOBIG: return sql::too_big;
    case SQLITE_MISUSE: return sql::misuse;
    case SQLITE_RANGE: return sql::range;
    case SQLITE_CANTOPEN:
    case SQLITE_NOTADB: return sql::cant_open;
    default: return sql::failed;
  }
}

class Statement final : public sql::Statement {
 public:
  explicit Statement(sqlite3_stmt* s) noexcept : s_(s) {}
  ~Statement() override { sqlite3_finalize(s_); }

  sql::Code bind_int(int at, std::int64_t x) noexcept override {
    return general(sqlite3_bind_int64(s_, at, x));
  }
  sql::Code bind_float(int at, double x) noexcept override {
    return general(sqlite3_bind_double(s_, at, x));
  }
  sql::Code bind_text(int at, sql::Bytes x) noexcept override {
    const char* p = x.len == 0 ? "" : reinterpret_cast<const char*>(x.ptr);
    return general(sqlite3_bind_text64(s_, at, p, x.len, SQLITE_TRANSIENT, SQLITE_UTF8));
  }
  sql::Code bind_blob(int at, sql::Bytes x) noexcept override {
    return general(x.len == 0 ? sqlite3_bind_zeroblob(s_, at, 0)
                              : sqlite3_bind_blob64(s_, at, x.ptr, x.len, SQLITE_TRANSIENT));
  }
  sql::Code bind_null(int at) noexcept override { return general(sqlite3_bind_null(s_, at)); }

  sql::Code step(bool& row) noexcept override {
    const int code = sqlite::step(s_);
    row = code == 1;
    return code < 0 ? general(-code) : sql::ok;
  }
  void reset() noexcept override { sqlite3_reset(s_); }

  int columns() noexcept override { return sqlite3_column_count(s_); }
  sql::Bytes name(int at) noexcept override {
    const char* p = sqlite3_column_name(s_, at);
    if (p == nullptr) return {};
    return sql::of(p);
  }
  bool is_null(int at) noexcept override { return sqlite3_column_type(s_, at) == SQLITE_NULL; }
  std::int64_t as_int(int at) noexcept override { return sqlite3_column_int64(s_, at); }
  double as_float(int at) noexcept override { return sqlite3_column_double(s_, at); }
  sql::Bytes as_bytes(int at) noexcept override { return bytes(s_, at); }

 private:
  sqlite3_stmt* s_;
};

class Connection final : public sql::Connection {
 public:
  explicit Connection(sqlite3* db) noexcept : db_(db) {}
  ~Connection() override { sqlite3_close_v2(db_); }

  sql::Code exec(const char* text) noexcept override { return general(-sqlite::exec(db_, text)); }
  sql::Statement* prepare(sql::Bytes text, sql::Code& code) noexcept override {
    sqlite3_stmt* s = sqlite::prepare(db_, text.ptr, text.len);
    if (s == nullptr) {
      code = general(-errno);
      return nullptr;
    }
    auto* out = new (std::nothrow) Statement(s);
    if (out == nullptr) {
      sqlite3_finalize(s);
      code = sql::no_memory;
    }
    return out;
  }
  std::int64_t changes() noexcept override { return sqlite3_changes64(db_); }
  sql::Code last_id(std::int64_t& id) noexcept override {
    id = sqlite3_last_insert_rowid(db_);
    return sql::ok;
  }
  std::string_view message() noexcept override { return sqlite3_errmsg(db_); }
  sql::Code begin() noexcept override {
    return exec(sqlite3_db_readonly(db_, "main") == 1 ? "begin" : "begin immediate");
  }

 private:
  sqlite3* db_;
};

inline sql::Db* connect(const char* path, int flags, int wait_ms) noexcept {
  sqlite3* db = open(path, flags);
  if (db == nullptr) return sql::none<sql::Db>(general(-errno));
  sqlite3_busy_timeout(db, wait_ms);
  auto* c = new (std::nothrow) Connection(db);
  if (c == nullptr) sqlite3_close_v2(db);
  return sql::connected(c);
}

}  // namespace bz::sqlite
