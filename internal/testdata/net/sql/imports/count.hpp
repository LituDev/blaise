// A driver for std.database.sql in as few lines as one takes.
#include <string>

namespace count {

using bz::sql::Bytes;
using bz::sql::Code;

class Statement final : public bz::sql::Statement {
 public:
  Code bind_int(int at, std::int64_t x) noexcept override {
    if (at != 1) return bz::sql::range;
    end_ = x;
    return bz::sql::ok;
  }
  Code bind_float(int, double) noexcept override { return bz::sql::unsupported; }
  Code bind_text(int, Bytes) noexcept override { return bz::sql::unsupported; }
  Code bind_blob(int, Bytes) noexcept override { return bz::sql::unsupported; }
  Code bind_null(int) noexcept override { return bz::sql::unsupported; }
  Code step(bool& row) noexcept override {
    row = ++at_ < end_;
    if (!row) at_ = -1;
    text_ = std::to_string(at_);
    return bz::sql::ok;
  }
  void reset() noexcept override { at_ = -1; }
  int columns() noexcept override { return 1; }
  Bytes name(int) noexcept override { return {reinterpret_cast<const unsigned char*>("n"), 1}; }
  bool is_null(int) noexcept override { return false; }
  std::int64_t as_int(int) noexcept override { return at_; }
  double as_float(int) noexcept override { return static_cast<double>(at_); }
  Bytes as_bytes(int) noexcept override {
    return {reinterpret_cast<const unsigned char*>(text_.data()), text_.size()};
  }

 private:
  std::int64_t at_ = -1;
  std::int64_t end_ = 0;
  std::string text_;
};

class Connection final : public bz::sql::Connection {
 public:
  Code exec(const char* sql) noexcept override {
    log_ += sql;
    log_ += ';';
    return std::string_view(sql) == "fail" ? static_cast<Code>(7) : bz::sql::ok;
  }
  bz::sql::Statement* prepare(Bytes sql, Code& code) noexcept override {
    if (sql.len == 0) return nullptr;
    code = bz::sql::no_memory;
    return new (std::nothrow) Statement;
  }
  std::int64_t changes() noexcept override { return 0; }
  Code last_id(std::int64_t&) noexcept override { return bz::sql::unsupported; }
  std::string_view message() noexcept override { return log_; }

 private:
  std::string log_;
};

}  // namespace count
