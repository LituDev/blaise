/* Calls the library through its generated header, from C (spec 14.1).
 * The emitter's tests compile this file against generated/capi.h and run
 * it; it returns the line of the first check that fails, or 0. */
#include <string.h>

#include "capi.h"

#define CHECK(c) \
  do { \
    if (!(c)) return __LINE__; \
  } while (0)

int main(void) {
  capi_shop_stock_EntryId id, other;
  capi_shop_stock_Item item = {7, 3, capi_shop_stock_Grade_Fine};
  uint16_t left = 99;
  uint32_t n = 0;
  uint64_t added = 0;
  size_t len = 0;
  char text[16];

  /* Values, records, enums and row IDs. */
  CHECK(capi_shop_stock_add(item, &id) == CAPI_OK);
  CHECK(capi_shop_stock_find(7, &other) == CAPI_OK);
  CHECK(other.slot == id.slot && other.gen == id.gen);
  CHECK(capi_shop_stock_find(8, &other) == CAPI_NONE);
  CHECK(capi_shop_stock_added(&added) == CAPI_OK && added == 1);

  /* What C can get wrong is refused before the library runs. */
  CHECK(capi_shop_stock_find(0, &other) == CAPI_BAD_ARGUMENT);
  CHECK(capi_shop_stock_find(10000, &other) == CAPI_BAD_ARGUMENT);
  CHECK(capi_shop_stock_find(7, NULL) == CAPI_BAD_ARGUMENT);
  item.code = 0;
  CHECK(capi_shop_stock_add(item, &other) == CAPI_BAD_ARGUMENT);
  item.code = 8;
  item.grade = 2;
  CHECK(capi_shop_stock_add(item, &other) == CAPI_BAD_ARGUMENT);
  CHECK(capi_shop_stock_added(&added) == CAPI_OK && added == 1);

  /* Errors are positive, and a set parameter is written either way. */
  CHECK(capi_shop_stock_take(id, 2, &left) == CAPI_OK && left == 1);
  CHECK(capi_shop_stock_take(id, 5, &left) == capi_shop_stock_StockError_Short && left == 1);
  other.slot = 5;
  other.gen = 1;
  CHECK(capi_shop_stock_take(other, 1, &left) == capi_shop_stock_StockError_Unknown && left == 0);
  other.slot = 4000000000u;
  CHECK(capi_shop_stock_take(other, 1, &left) == capi_shop_stock_StockError_Unknown);

  /* Text in and out. */
  CHECK(capi_shop_stock_rename(id, "caf\xc3\xa9", 5) == CAPI_OK);
  CHECK(capi_shop_stock_rename(id, "caf\xc3", 4) == CAPI_BAD_ARGUMENT);
  CHECK(capi_shop_stock_rename(id, "a name that is too long", 23) == CAPI_BAD_ARGUMENT);
  CHECK(capi_shop_stock_rename(id, NULL, 1) == CAPI_BAD_ARGUMENT);
  CHECK(capi_shop_stock_name(id, text, 2, &len) == CAPI_TOO_SMALL && len == 5);
  CHECK(capi_shop_stock_name(id, text, sizeof text, &len) == CAPI_OK);
  CHECK(len == 5 && memcmp(text, "caf\xc3\xa9", 5) == 0);

  /* Lists in. */
  {
    const uint16_t counts[3] = {1, 2, 65535};
    const uint16_t codes[2] = {9999, 1};
    const uint16_t wrong[2] = {9999, 10000};
    CHECK(capi_shop_stock_total(counts, 3, &n) == CAPI_OK && n == 65538);
    CHECK(capi_shop_stock_total(counts, 9, &n) == CAPI_BAD_ARGUMENT);
    CHECK(capi_shop_stock_total(NULL, 0, &n) == CAPI_OK && n == 0);
    CHECK(capi_shop_stock_sum_codes(codes, 2, &n) == CAPI_OK && n == 10000);
    CHECK(capi_shop_stock_sum_codes(wrong, 2, &n) == CAPI_BAD_ARGUMENT);
  }

  /* Lists out. */
  {
    capi_shop_stock_Item items[8];
    uint16_t codes[8] = {42, 0};
    item.code = 9;
    item.count = 1;
    item.grade = capi_shop_stock_Grade_Plain;
    CHECK(capi_shop_stock_add(item, &other) == CAPI_OK);
    CHECK(capi_shop_stock_all(items, 1, &len) == CAPI_TOO_SMALL && len == 2);
    CHECK(capi_shop_stock_all(items, 8, &len) == CAPI_OK && len == 2);
    CHECK(items[0].code == 7 && items[0].count == 1 && items[0].grade == capi_shop_stock_Grade_Fine);
    CHECK(items[1].code == 9 && items[1].grade == capi_shop_stock_Grade_Plain);
    len = 1;
    CHECK(capi_shop_stock_fine_codes(codes, 8, &len) == CAPI_OK);
    CHECK(len == 2 && codes[0] == 42 && codes[1] == 7);
    len = 1;
    codes[0] = 0;
    CHECK(capi_shop_stock_fine_codes(codes, 8, &len) == CAPI_BAD_ARGUMENT);
  }

  /* An inout value. */
  {
    uint8_t v = 254;
    CHECK(capi_shop_stock_bump(&v) == CAPI_OK && v == 255);
    CHECK(capi_shop_stock_bump(&v) == CAPI_OK && v == 255);
  }

  /* Parameters named like a wrapper's own variables. */
  {
    const uint16_t in[2] = {9, 65535};
    uint16_t half[4];
    size_t n = 0;
    CHECK(capi_shop_stock_halved(in, 2, 1, 0, 0, half, 4, &n) == CAPI_OK);
    CHECK(n == 2 && half[0] == 4 && half[1] == 32767);
  }

  /* An array changed where it is. */
  {
    uint32_t v[3] = {8, 9, 10};
    CHECK(capi_shop_stock_halve(v, 2) == CAPI_OK);
    CHECK(v[0] == 4 && v[1] == 4 && v[2] == 10);
    CHECK(capi_shop_stock_halve(NULL, 0) == CAPI_OK);
    CHECK(capi_shop_stock_halve(NULL, 1) == CAPI_BAD_ARGUMENT);
  }

  /* Parameters named like words of C, and an error as a value. */
  {
    uint8_t v = 0;
    CHECK(capi_shop_stock_words(1, 2, 4, "ab", 2, &v) == CAPI_OK && v == 5);
    CHECK(capi_shop_stock_number(capi_shop_stock_OddError_Ten, &v) == CAPI_OK && v == 10);
  }

  /* reset empties the tables and the states. */
  capi_reset();
  CHECK(capi_shop_stock_find(7, &other) == CAPI_NONE);
  CHECK(capi_shop_stock_added(&added) == CAPI_OK && added == 0);
  return 0;
}
