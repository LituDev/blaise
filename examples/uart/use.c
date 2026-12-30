/* Runs the driver against a block of memory in place of the device: a
 * register keeps what is written to it, and nothing arrives by itself. */
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include "uart.h"

void blaise_trap(const char* what) {
  printf("trap: %s\n", what);
  exit(1);
}

static volatile uint32_t regs[8];
enum { DATA = 0, INTERRUPTS = 1, FIFO = 2, LINE = 3, STATUS = 5, SCRATCH = 7 };

#define CHECK(e) \
  if (!(e)) return printf("line %d: %s\n", __LINE__, #e), 1

int main(void) {
  const uint64_t base = (uint64_t)(uintptr_t)regs;
  uint8_t b = 0;
  uint64_t lost = 1;
  bool any = true;

  uart_reset();
  CHECK(uart_serial_port_send((const uint8_t*)"x", 1) == uart_serial_port_PortError_NotOpen);
  CHECK(uart_serial_port_interrupt(&any) == UART_OK && !any);
  CHECK(uart_serial_port_open(base, 0) == UART_BAD_ARGUMENT);
  CHECK(uart_serial_port_open(UINT64_MAX, 1) == UART_BAD_ARGUMENT);
  CHECK(uart_serial_port_open(base, 0x0102) == UART_OK);
  CHECK(regs[SCRATCH] == 0xA5 && regs[LINE] == 3 && regs[FIFO] == 7 && regs[INTERRUPTS] == 1);
  CHECK(regs[DATA] == 2); /* the low half of the divisor */

  CHECK(uart_serial_port_send((const uint8_t*)"no", 2) == uart_serial_port_PortError_Timeout);
  regs[STATUS] = 0x20;
  CHECK(uart_serial_port_send((const uint8_t*)"yes", 3) == UART_OK && regs[DATA] == 's');

  CHECK(uart_serial_port_interrupt(&any) == UART_OK && !any);
  CHECK(uart_serial_port_receive(&b) == UART_NONE);
  regs[STATUS] = 0x21; /* a device that never says it is empty */
  regs[DATA] = 'q';
  for (int i = 0; i < 65; i++) CHECK(uart_serial_port_interrupt(&any) == UART_OK && any);
  CHECK(uart_serial_port_lost(&lost) == UART_OK && lost == 65 * 16 - 1024);
  for (int i = 0; i < 1024; i++) CHECK(uart_serial_port_receive(&b) == UART_OK && b == 'q');
  CHECK(uart_serial_port_receive(&b) == UART_NONE);
  puts("ok");
  return 0;
}
