# Sockets for light tasks

The design of sockets for light tasks (docs/light-tasks.md): a server written as
one simple task per client, on every core. What was measured comes from a prototype
in C++, on a Mac and, in two rounds, on Linux. The first version of this page chose
one event source for all workers, from the Mac's numbers. Linux showed that this is
too few: there are as many as workers, and a watcher.

**What is built** is all of it: the slots and event sources (`bz::sock`
in blaise.hpp), and the waits of light tasks, whose workers sleep in the sources. See "What stage B built" and "What stage C built".

An *event source* is a queue of the system that says which sockets are ready:
kqueue on macOS, epoll on Linux. A *worker* is a thread that runs light tasks.
To *park* is to put a task aside until something wakes it.

## In short

| Question | Answer | Why |
|---|---|---|
| One source per worker, or one for all? | As many as workers, but they belong to nobody: any worker may ask one that is free, and a watcher asks what was left alone for 1 ms | On Linux one source stops at 1.1M answers a second with 50 clients, where one per worker gives 3.3M. But a source that only its worker asks is stuck when the worker is: 20 ms at worst. With the watcher 3 ms, at no cost in speed |
| Edge or level? | Edge: an event says that something changed | Level repeats itself while a task has not read yet: up to 3 useless events and a second `recv` for each request, 14% slower on both systems |
| Register once, or arm for each wait? | Once, at the first wait | Arming is one more system call for each request: 3 to 27% slower with one worker, 45% with 12 on one source and 1,000 clients |
| One listener, or one per worker? | One | On macOS all connections go to one of the listeners. On Linux several open 30 to 40% more connections a second than one, but one does as well when a socket is registered at its first wait |
| Will it be faster on every core? | On Linux yes. Not on macOS with tiny answers | On Linux 8 workers with a source each give 6 times what one gives. On macOS 4 threads are slower than 1, for nginx and hyper too |

## What was measured

Two machines, client and server on the same one, over loopback; a request of 64
bytes, an answer of 128:

- *The Mac*: an Apple M4 (4 fast cores, 6 slow), 4 workers and 4 client threads
  unless said.
- *Linux*: a Ryzen 9 9950X, a container that may use 24 of its 32 threads, Linux
  7.0, 12 workers and 12 client threads.

The prototype has the scheduler's rules of docs/light-tasks.md in a simple form: a queue per
worker under a small lock, stealing by halves, at most half of the workers searching.
Each row is the median of 3 to 5 runs of 0.5 to 1 s, the variants in turn and in both
orders.

**What the numbers cannot say.** The client takes as much of the machine as the
server. On Linux 12 workers and 12 client threads share 24 hardware threads, two to
a core, so with more workers the two fight for cores. The load was 4 to 8 on the Mac
and 6 to 9 on Linux, partly from other work: differences under some 5% mean nothing.
Loopback is no network. The worst time is that of a single answer among hundreds of
thousands, and moves much between runs.

### More threads do not help tiny answers on macOS

| 50 connections, answers a second | 1 thread | 4 | 10 |
|---|---|---|---|
| nginx | 321k, 326k | 208k, 210k | |
| hyper | 298k, 319k | 208k, 209k | 206k, 208k |
| The prototype | 386k to 402k | 213k to 221k | 218k with 8 |
| The prototype, 20 us of work for each | 42k | 139k | 195k with 8 |

The prototype's first row is 14 rounds in turn; in each of them one worker was ahead.
One worker suffers more when the Mac does something else: in another run it fell to
171k.

An answer takes 2.5 us of processor time with one worker and 14 with four. The
rest is in the kernel, where the threads are in each other's way. So on a Mac "near
nginx and hyper" is to be judged with the same number of threads, and a gain from
more cores shows only when a request costs something, or on Linux.

This is no fault of ours, but the scheduler can make it less bad: see "What stage
2b must provide", point 9.

### On Linux they do help

| k/s | 1 worker | 2 | 4 | 8 | 16 |
|---|---|---|---|---|---|
| 50 connections, one source | 414 | 788 | 1,061 | 1,128 | 1,080 |
| 50 connections, a source per worker | | | 1,440 | 2,425 | 2,537 |
| 1,000 connections, one source | 520 | 859 | 1,412 | 2,325 | 2,496 |
| 1,000 connections, a source per worker | | | 1,733 | 3,093 | 3,469 |

One source stops at 4 workers with 50 connections. nginx and hyper were not run
there.

### Whose event source

- *Own, accepted*: a source per worker, a socket stays where it was accepted.
  This was the first plan.
- *Own, dealt*: a source per worker, sockets are dealt out in turn.
- *Shared*: one source. One worker at a time asks it, the others sleep on a
  condition variable. This is Tokio's way.
- *Shared, all*: one source, and every idle worker sleeps in it.

The Mac:

| 4 workers | Own, accepted | Own, dealt | Shared | Shared, all |
|---|---|---|---|---|
| 1 connection, no work: CPU for an answer, us | 4.0 | 4.0 | 4.2 | 10.1 |
| 50 busy, no work: k/s; 99% under, us | 214; 344 | 213; 295 | 214; 328 | 215; 319 |
| 10,000 open, 200 busy, no work | 210; 2,160 | 216; 1,970 | 215; 2,000 | 218; 2,160 |
| 50 busy, 20 us of work | 139; 623 | 152; 401 | 150; 541 | 151; 868 |
| 1,000 busy, 20 us of work | 149; 10,700 | 151; 7,200 | 149; 16,000 | 150; 21,500 |
| All 50 busy clients in one worker's source, 20 us | as dealt | 132; 672 | 138; 655 | 140; 950 |

Linux:

| 12 workers | Own, accepted | Own, dealt | Shared | Shared, all |
|---|---|---|---|---|
| 1 connection, no work: k/s; CPU for an answer, us | 226; 2.6 | 219; 2.7 | 229; 2.6 | 224; 2.6 |
| 50 busy, no work: k/s; 99% under, us | 1,308; 82 | 3,327; 96 | 1,108; 125 | 2,143; 104 |
| 1,000 busy, no work | 3,174; 1,340 | 3,883; 820 | 2,596; 1,410 | 2,693; 3,210 |
| 10,000 open, 200 busy, no work | 3,120; 401 | 3,768; 113 | 1,806; 287 | 2,759; 225 |
| All 50 busy clients in one worker's source, 20 us | 432; 270 | 427; 287 | 464; 193 | 502; 295 |
| All 4 busy clients in one worker's source, 20 us | 88; 61 | 88; 57 | 126; 53 | 155; 38 |

- **One source is too few on Linux**, by 1.5 to 3 times with tiny answers. The
  kernel's queue is not what limits: when all workers sleep in the same one, it gives
  twice as much with 50 clients. With one worker asking at a time, that worker hands out every event
  and the others steal from it, 1.4 tasks stolen for each answer against 0.1.
- **"Where it was accepted" is often one worker.** One task accepts, so on the Mac
  one worker had 50 of 50 sockets, and 993 of 1,000. The plan's rule can end as one
  source with one worker to serve it: 1,308k with 50 clients on Linux, against
  3,327k dealt.
- **Own sources are worst when the load is uneven**, by 30 to 43% with 4 busy
  clients in the same one: others only help once tasks are queued.
- *Shared, all* gives each request to another worker, whose cache is cold: on the Mac
  more than twice the processor time for one connection.
- On the Mac the sources differ in the tail only. 10,000 idle connections cost
  nothing there: 4.5 us an answer with them, 4.7 without.

### A worker that is held

One request in 10,000 calculates for 20 ms. The time of the *other* requests, 50
busy clients, 5 us of work, in us:

| | Mac: 99.9% | Mac: worst | Linux: k/s | Linux: 99.9% | Linux: worst |
|---|---|---|---|---|---|
| Own, dealt | 19,900 | 19,900 | 1,176 | 852 | 19,900 |
| Own, dealt, and busy workers ask a source nobody asked for 1 ms | 1,610 | 19,900 | 1,174 | 1,050 | 7,470 |
| Shared | 705 | 1,740 | 804 | 442 | 1,970 |
| Shared, all | 819 | 19,900 | 1,102 | 188 | 3,340 |

With a source that only its worker asks, all who are registered there wait for the
one who calculates, though other workers have time. That busy workers look at the
others' sources now and then is not enough.

A shared source has the same hole in one place: a worker takes one event, the
others sleep, its task calculates, and nobody asks the source. With 4 busy clients:

| | Mac: worst, us | Mac: CPU for an answer with 1 connection, us | Linux: worst, us |
|---|---|---|---|
| Shared, as Tokio does by default | 19,900 | 4.7 | 14,700 |
| Who leaves the source always wakes another to take it | 116 | 7.8 | |
| A watcher wakes one when nobody asked for 1 ms | 2,080 | 4.4 | 1,670 |

So the watcher closes the hole at no cost there. With several sources it must do
more. A source for each of 4 workers, 50 busy clients, on the Mac while it was busy
(median of 5 runs, and the range):

| The watcher | Worst, ms |
|---|---|
| None | 19.9 |
| Asks each source that nobody asked for 1 ms | 21.0 (19.9 to 33.6) |
| And hands on the queue of a worker that did not get on for 1 ms | 3.7 (2.7 to 7.5) |

A second batch, of 4 runs, was less good: 6.5 ms with the last one (3.7 to 20.4), and
3.2 when the watcher looks every half millisecond (2.0 to 19.4). So a run can still
have a wait of 20 ms. Whether that is the busy Mac, which also keeps the watcher
waiting, or a third place where a task is stuck, was not known. Linux did not show
it: see the second round.

Tasks are stuck in two places: in the source, and in the queue of the worker, which
nobody steals from when all have work of their own. The spare thread of the first plan emptied
that queue after 5 ms; here it is done after 1. The 99% rises from 0.4 to 1.2 ms, since
those who waited 20 ms before, and asked for nothing in that time, now wait 1 and ask
again.

### How many sources: the second round on Linux

The same machine, 12 workers and 12 client threads, load 4 to 5. *W* is one source
for each worker. *Look* is a watcher that asks the sources left alone for 1 ms;
*hand on* also gives away the queue of a worker that is held.

| k/s | Own, dealt | 1 | 2 | 4 | W | W, look | W, hand on |
|---|---|---|---|---|---|---|---|
| 50 busy, no work | 3,210 | 1,132 | 2,988 | 2,537 | 3,344 | 3,395 | 3,382 |
| 1,000 busy, no work | 3,745 | 2,770 | 3,017 | 3,214 | 3,874 | 3,838 | 3,745 |
| 10,000 open, 200 busy | 3,759 | 1,856 | 2,937 | 3,147 | 3,638 | 3,698 | 3,711 |
| 50 of 1,000 busy, all in one source, 20 us | 412 | 465 | 496 | 493 | 431 | 439 | 435 |
| 4 busy, all in one source, 20 us | 88 | 129 | 127 | 125 | 86 | | 87 |

The worst answer while one request in 10,000 holds its worker for 20 ms, 50 busy
clients, in ms:

| Sources | Worst |
|---|---|
| Own, dealt | 19.9 to 20.4 |
| 1 | 1.6 to 3.5 |
| 2 | 2.0 to 2.8 |
| 4 | 6.4 to 14.4 |
| 4, hand on | 2.2 to 3.3 |
| W | 19.9 to 20.4 |
| W, look | 5.8 to 10.5 |
| **W, hand on** | **3.1 to 3.3**, in five runs |
| W, hand on, every half millisecond | 2.8 to 3.4 |

- **W with the watcher that hands on is chosen.** It is as fast as a source that only
  its worker asks, and no answer waited for 20 ms. With 4 busy clients the worst was
  1.6 ms. The aim was 2 ms; about 3 is accepted.
- A watcher that looks every half millisecond gains nothing: the worst is the same,
  and the 99% goes from 201 to 541 us. It stays at 1 ms.
- **W loses when the busy clients are few and all in one source**: 87k against 129k
  with 4 of them, half of the answers under 45 us against 29. A worker that is free
  then has nothing to steal yet, and does not ask that source for 100 us. It takes bad
  luck in the slots' numbers, with few clients busy. It is worth another look, but no
  reason to wait.

With other numbers of workers, W sources, in k/s:

| Workers | 2 | 4 | 8 | 16 |
|---|---|---|---|---|
| 50 connections | 919 | 1,435 | 2,536 | 2,532 |
| 1,000 connections | 906 | 1,826 | 2,978 | 3,393 |

With 4 sources, 8 workers gave 2,445 and 2,750, and 16 gave 2,284 and 2,936.

TSan found no race in any of the ten variants there.

### Edge, level, arming

1 worker, 1,000 busy connections:

| | Mac, k/s | Linux, k/s | For each request |
|---|---|---|---|
| Edge; a read that did not fill its room ends the reading | 381 | 567 | 1 `recv` |
| Edge, registered for writing too | 379 | 540 | 1 `recv`; on the Mac 1 useless event |
| Armed for each wait (`EV_DISPATCH`, `EPOLLONESHOT`) | 360 | 549 | 1 `recv`, 1 more call |
| Edge, reading until there is nothing | 356 | 554 | 2 `recv` |
| Level | 326 | 488 | 2 `recv`, 3 useless events |

With 50 connections on Linux: 542, 541, 398, 459 and 428k. With 12 workers on one
source: edge 2,542k, level 2,236k and armed 1,396k with 1,000 connections; 1,073k,
1,004k and 1,215k with 50, the last at half again as much processor time.

A short read says that the socket is empty: what comes later is a new edge. That
saves half of the reads. But it has a trap: **when the last bytes and the end of
the connection come together, there is one event for both.** The task reads the
bytes, believes the socket empty, and waits for an end that was already told. In
the prototype on the Mac 6 of the first 6 such connections stayed open, on Linux 6 of
235 and of 41. With the end kept in the slot, none of 1,000 did on either.

### Accepting

Connections opened, asked once and closed, a second, in three runs: 36k to 50k with
one listener and an own source, 49k to 56k with a shared one, 39k to 58k with a
listener per worker (`SO_REUSEPORT`). They differ no more than the runs of one do:
the client and the kernel are the limit. On macOS all connections went to the
listener that was opened last.

On Linux, in thousands:

| | Connections a second | CPU for each, us |
|---|---|---|
| One listener, registered at accept, own source | 271 to 280 | 10.5 to 14.1 |
| One listener, registered at accept, shared source | 265 to 285 | 11.7 to 13.8 |
| One listener, registered at the first wait, in the source of the worker that runs the task then | 361 to 380 | 9.6 to 10.5 |
| A listener per worker (`SO_REUSEPORT`) | 358 to 398 | 11.9 to 12.6 |

The second round, with W sources, in thousands a second:

| Registered at the first wait, in | |
|---|---|
| The first source of the worker that runs the task then | 354 to 359 |
| **The slot's own source** | 357 to 358 |
| The slot's own source, but already at accept | 280 to 301 |
| A listener per worker | 370 to 382 |

What counts is *when* a socket is registered, not where. So it goes in its slot's
source, and the language needs no word for several listeners.

### Waking, and locks

- A thread asleep is awake 4.7 us after the call that wakes it, on a condition
  variable, and 4.8 us in kqueue. The waker pays 0.5 us either way.
- Six locks of the socket's slot for each request, taken by nobody else, cost
  nothing that can be measured (363k and 362k).

## What Tokio does, and what we take

Read in tokio 1.54.1 and mio 1.2.5.

| Tokio | We |
|---|---|
| One source for all; the worker that finds it free sleeps in it, the others on a condition variable | Take the second half, for each of several sources. One is too few on Linux |
| Edge, registered once | Take |
| A short read or write means "no more now" | Take. Not with `WSAPoll`, which is level |
| The end of a connection is remembered for good | Take, but a read that then finds nothing forgets it, so that a wrong mark cannot make a task turn for ever |
| A count of the source's rounds, so that a task does not wipe what a newer event said | Leave. We wipe *before* the read, and then nothing newer can be lost |
| Registered for reading and writing at once | Leave. Writing is added when a write is first cut short, which most connections never see |
| The socket's state is on the heap, counted, and freed by the source's owner, as an event may still name it | Leave. Slots are static memory; an event names the slot and its generation |
| Any number may wait for one socket, in a list | Leave. One reader and one writer; a second one fails |
| A task that never has to wait gives way after 128 operations | Take, see point 7 |
| The source is asked every 61 tasks, up to 1,024 events | Take 61; fewer events at a time |
| Who leaves the source with one event does not wake another | Leave: the watcher |

## The design

### Sources

There are N sources, as many as workers; a program with no workers has one.
Everything below holds for any N. A socket's source is its slot modulo N,
so nothing has to be remembered or chosen, and sockets are spread evenly whoever
accepted them. No worker owns a source. Each has one it looks at first: its own
number modulo N.

- **To ask** a source is not to wait: the worker tries its lock, and goes on if
  another has it or sleeps in it. A worker asks its first source every 61 tasks and
  when its queue is empty. When there is nothing to steal either, it asks the others
  that nobody has asked for 100 us.
- **To sleep**, it takes the first source in which nobody sleeps, from its own
  onward. Who only asks does not count, and does not keep it out. If someone sleeps in
  each, it sleeps on its condition variable. So when all workers sleep, someone sleeps
  in every source.
- **The watcher** wakes each millisecond while a worker is awake. It asks the
  sources that nobody asked for 1 ms and in which nobody sleeps, and gives the tasks
  to a worker that sleeps, or to one that gets on. It also hands on the queue of a
  worker that is held: with every worker busy nobody would steal from it. (Stage 2b's
  spare thread does this too, after 5 ms.)

A source gives 256 events at a time. Another number was not measured.

On Linux the time to wait is rounded *up* to a millisecond. Rounded down, a worker
would turn for the last part of one.

### The slot of a socket

```
struct Slot {
  Lock     m;            // held for a few instructions, never over a call that reads or writes
  uint32_t gen;          // what a Conn names, with the slot's number
  Kind     kind;         // Free, Listener, Conn, Closing
  Socket   s;
  bool     registered, writes;   // with the source; for writing too
  Side     in, out;      // reading (and accepting), writing (and connecting)
};
struct Side {
  bool     busy;         // someone reads: from the start of the call to its end, waits included
  Mark     mark;         // Try, Dry, Over
  Ticket   who;          // who waits, or nobody
};
```

One small lock guards all of a slot. Tokio does more with single atomic words. The
lock costs nothing that shows, and turns most of the races below into "who has the
lock first".

`Try`: a call may find something. `Dry`: it would not, and in a registered slot only
an event changes that. `Over`: the other side ended, or the line broke. A new slot
starts at `Try`.

**A read, an accept, a write:**

1. Lock. The generation is another: `Stale`. The side is busy: `Invalid`. Else it
   is busy now. `Dry`, in a registered slot: with no `within:` it is `Wait`, with no
   system call; else go to 4.
2. Remember the mark, and make it `Dry`. Copy the descriptor. Unlock, and make the
   system call.
3. Lock. Bytes came: done, and the mark becomes `Over` if that was the one
   remembered, or `Try` if they filled all the room and it is still `Dry`. The end
   came: `Over`, and `Closed`. Nothing came: the mark stays, `Dry` or what an event
   made of it during the call.
4. The slot was closed meanwhile: `Stale`. The mark is not `Dry`: go to 2. Else
   register if need be, write the ticket in `who`, unlock, and park.
5. Awake again: lock, take the ticket out if it is still there, then go to 4, or
   give `Wait` if the time is up and the mark is still `Dry`.
6. On every way out the side is no longer busy. Who finds the slot closed and is
   the last to leave closes the descriptor and frees the slot.

**An event** carries the slot and its generation. Lock; another generation: drop
it. Else the mark of the side it is for becomes `Try`, or `Over` at an end (an error
is for both sides), and that side's ticket is taken out. Unlock, then wake the
ticket. Registering a socket where something is already there gives an event, so
nothing is lost by doing it late.

**Close.** Lock, raise the generation, take out both tickets, take the socket off
the source, unlock, wake them: they give `Stale`. If a side is busy, the last to
leave closes the descriptor; else close does. The system can thus not give the
number to another connection while a call still uses it.

**Closing connections** that still have something to send, or whose other side is
still sending, are served by whoever asks the source.
They stand in two lines, of 2 s and of 10 s (TLS), each in the order of its
deadline, so only the first is looked at. Close has raised the generation, so such a
connection is not taken off the source but registered again under the new one: else
its events would be dropped as late.

**The table.** Free slots are in a list, since a search through the table would be
10,000 steps for each `net.accept`. The list has the table's one lock.

### Waiting outside a light task

In a simple server it is `main` that accepts, and `main` is a thread
of its own. It waits in the same slot, with a ticket that names a condition
variable, and a worker wakes it, as with channels. So the first `within:` on a
socket starts the workers, as the first `go light` does. Each such accept costs a
sleep and a wake, about 5 us. A server that opens many connections a second accepts
in a light task, and serves with `std.net.http.server`.

A program with no light task has no workers to start. Its first `listen` or `connect` starts one
thread, which sleeps in the one source and wakes who waits: so a program of one thread that
uses a socket has two.

### In the language

SPEC.md 12.1 has it. What the design adds:

- A second reader of a socket gets `Invalid`.
- `Wait` still means that nothing could be done in time.
- `select` has `c ready ->` for reading. It gives the ticket to the slot and takes
  nothing: the arm's own `read` then finds the bytes. The arm keeps the side busy
  while the `select` waits.
- `net.connect(..., within:)` starts to connect, waits for writing, then asks the
  system for the outcome.

### Windows

`WSAPoll` is level and knows only the sockets it was given. So there a slot counts
as armed while someone waits, a short read says nothing, and who parks wakes the
worker that is in `WSAPoll`, through a socket to itself, so that it starts again
with the new one. Every wait costs that, and time that grows with the sockets. The
same code can run on Linux and macOS (`BZ_NET_POLL`), where it is tested.

### Not chosen

- *io_uring and completion ports.* The kernel writes into the task's memory while
  it waits. A deadline or a close must then wait for the kernel to let go. It could
  come later behind the same slots.
- *A task pinned to its socket's worker.* No stealing, and one busy worker is slow
  while others rest.

## TLS

What a socket does when it speaks TLS.

**One reads while another writes.** The first design had both sides busy together,
since OpenSSL allows one call at a time on a session. A chat server could then not
write to a client while a task waits to read from it. That is not needed. What
OpenSSL cannot bear is two calls at once, not two calls under way: so the session has
a lock that is held for one call of OpenSSL, and never while anyone waits. Reading
and writing are busy apart, as without TLS. `Invalid` is for a second reader or a
second writer only.

It works because OpenSSL never waits to write here. What it wants to send goes to a
buffer of ours, `out`, and from there to the socket. So it never stops in the middle of
a write, which it would want to be asked again before anything else.

**What each waits for:**

| Who | Waits for |
|---|---|
| A read | Something to come: OpenSSL said `WANT_READ` |
| A write | `out` to be empty; or, during a handshake, something to come |
| `tls.connect` | Something to come |

- So a read may wait beside a write for the same side of the socket. A ticket says
  which side it waits for, and an event wakes all whose side it is.
- **`out` is emptied by the source.** Who leaves bytes in it registers the socket for
  writing. The event then wakes the write that waits for that, and with none, who asks
  the source sends them. So an answer gets out though its task waits for a channel, and
  a read does not wait to write. There is one exception: when more than 64 KiB wait to be
  sent, a read waits until they are gone. Else one who asks for new keys without end and
  takes no answer would have us keep more and more of them.
- **Bytes OpenSSL holds are seen first.** A read always asks OpenSSL. It is OpenSSL's
  own read of the socket that is left out when the mark is `Dry`. That is where the
  mark is kept, since a write reads the socket too, during a handshake.
- A write may read bytes that a read waits for, between that read's last look and its
  ticket. No event comes for them any more. So the session counts how often it got
  bytes, and a read whose count is old looks again. OpenSSL 3.6 and 4.1 take no more in a
  handshake than they need, and then the mark says `Try` too. But they promise nothing
  about it.

**The handshake of an accepted connection is in its first read or write**, by the task
that serves it and within the deadline of that call. `accept` gives the connection at
once: else one client that says nothing would keep all others out. When the deadline
passes in the middle, the call is `Wait`, and the next one goes on from there.
`tls.connect` waits for the whole handshake, with a deadline of its own.

A handshake calculates on its worker: the signature, mostly. See "What a signature
costs".

**Close** has OpenSSL write its notice, if the handshake is over, and sends what is in
`out`. What the socket does not take at once is sent by who asks the source, for 10
seconds at most: a second line, beside the one of 2 seconds. Then the connection is
closed as one without TLS. A line that ends with no notice is `Failed`, one with it
`Closed`, as before.

**Locks.** The session's is taken before the slot's, never after. It is a lock that
sleeps, since a signature takes long. The session is freed with the slot, by the last
to leave; who sends for a connection, or asks its version, counts as one who is there.

Races, each with a forced order:

| | What can happen | What prevents it |
|---|---|---|
| T1 | Bytes are in OpenSSL and none in the socket: a read sleeps | A read asks OpenSSL first |
| T2 | A write takes from the socket what a read is about to wait for | The count of the session |
| T3 | An answer stays in `out`, as nobody calls any more | The source sends it |
| T3b | A write leaves more just as the one who sends for the source ends: its event found someone sending | That one looks once more, under the lock, before it goes |
| T4 | Who sends for a connection empties `out` as a write goes to sleep for that | The one who emptied it takes the ticket |
| T5 | Close during a handshake, or while someone sends for the connection | The last to leave ends it |
| T6 | The deadline passes in the middle of a handshake | It is kept, and the next call goes on |
| T7 | Close while the other side takes nothing | The line of 10 s, and nobody waits |
| T8 | One writes while another waits to read | The session's lock is not held by who waits |
| T9 | A write waits for something to come, in a handshake; a read for `out` to be empty | A ticket says for which side, and an event wakes all whose side it is |

**What a signature costs.** It holds its worker once for each handshake that a server
accepts. The longest call of OpenSSL in one, on the Mac (OpenSSL 4.1.1, median of 300, the
thread's own time, machine in use):

| Key | Longest call | 99 % |
|---|---|---|
| P-256 | 0.11 ms | 0.15 ms |
| RSA 2048 | 0.42 ms | 0.59 ms |
| RSA 3072 | 1.02 ms | 1.37 ms |
| RSA 4096 | 2.14 ms | 2.73 ms |

So with P-256 it is no more than other work of a task. With RSA 4096, a worker does fewer
than 500 handshakes a second and nothing else.

**What was built.** All of this, in `bz::sock` and `bz::sock::tls`. `tls::Start` is
`tls.connect` in three parts (begin, attempts, end), for light tasks. The orders are in
`internal/emit/testdata/sock_tls.inc`, and fourteen rules are broken one at a time.
`internal/testdata/net/withintls` is a light task that serves HTTPS.

## What stage B built

The runtime's part is one block of blaise.hpp, `bz::sock`, after the few things it asks
of the system (`bz::net`). It is compiled in when a program calls a function of `Net`,
has a socket in a `select`, or uses `std.crypto.tls` (`BZ_SOCK`).

- `begin`, `attempt`, `arm`, `disarm` and `end` are the steps 1 to 6. A thread runs
  them in `run`; a light task runs the same ones in `light::socket`, and parks between
  `arm` and `disarm`.
- `claim`, `sleep`, `leave`, `rouse` and `look` have the shapes of the scheduler's
  `Elsewhere` (`claim` is its `take`). `left_alone` is for the watcher.
- **In a program with no light task a thread sleeps in the one source**, and wakes who
  waits.
- `Ticket`, `open`, `close`, `wake`, `sleeper` and `sleep` are the scheduler's.

It differs from the first design in this:

- **An `accept` with a deadline waits for a free slot too.** `Full` at once would make
  `else continue` turn without end while the table is full, since the connection still
  waits. The listener stands in a list, and who frees a slot marks it `Try`. When
  the system has no descriptor left it is `Full` at the deadline as well.
- A closed connection is kept for its two seconds only when something came from the
  other side in the last two.
- A closed connection is read from 16 times at most, of 4 KiB, before others get
  their turn. It is then registered again, which tells of what is left: the edge for
  that is gone. Nothing but the end and the two seconds cuts it.
- **A wake of a source may be found by one who only asks it**, while the worker it is
  for is about to sleep there. The system tells it once, so who asks passes it on.
- With poll, closing a socket wakes who sleeps with it. On Linux a sleeping poll keeps
  the socket open: the other side is told of no end, and a listener's port stays taken.
- One lock of a source, for who asks, is gone: see R13.

`internal/emit/sock_test.go` forces each race below, with 1, 2 and 4 workers, plain,
with `poll`, under ASan and under TSan; then clients come and go while every named
point is delayed at random. Seventeen rules of the runtime are broken one at a time,
and a forced order must show each. The workers are the scheduler's own, and most
orders are run twice: a thread waits, and a light task.

## What stage C built

- **The waits.** `accept`, `read`, `write` and `connect` with a deadline, and
  `tls.connect`, are waits for `waits` in waits.go. The emitter makes each of them an
  object of the runtime (`sock::Reading`, `Writing`, `Accepting`, `Connecting`,
  `tls::Start`), which is in the frame. It is begun before the wait, `light::socket` is
  run again each time the task goes on, and `end` gives what the call gives. The calls of
  threads are made of the same objects. The buffer a call reads into or writes from
  stays where it is, so it is held like an `inout` argument of a function that waits.
- **`tls.connect` is known by its name.** It is the one function of a contract that is a
  wait (`SocketWait` in waits.go). Its C++ function is written twice, and the one for
  light tasks is called to begin and again for the result.
- **The sources are made before `main`,** as many as workers, in a program with light
  tasks. A worker must see them before it sleeps for the first time. The first socket
  starts the workers, whoever makes it.
- **`c ready ->` in `select`.** An arm begins like a read, so its side is busy while the
  select looks, and it only peeks (`sock::Ready`). One ticket is left at every socket and
  in the line of every channel, and all are taken back before the next look. A task woken
  by a socket still stands in line at its channels: `settle` knows one channel by the
  number of lines, so it is told that there are sockets too. A listener is ready only with
  a slot free, else a loop around `accept` would turn without end. Who was told of the free
  slot and takes another arm tells the next. Orders S1 to S5.
- **HTTP: `std.net.http.server`.** What it has is one connection: the program
  has the accept loop and a group of tasks, five lines, and each task asks its session for
  the next request and answers it. So nothing is called back, and a task keeps what it
  knows of its client in its own variables. All of a session is in the task's frame, and
  no memory is asked for but to put a chunked body together. An answer goes out in pieces
  of 4 KiB as the client takes them. The rest of a request
  has one deadline for all of it. `std.net.websocket.line` is the same for a WebSocket.
- **`std.net.http.client` and `std.net.smtp`** give each call what is left of their
  time. They take `Net` and `Clock`, as a task is not given `System`. A server may answer
  before it has read all, and read no more until that is taken: while a request goes out,
  a write waits 20 ms at most before the client looks for an answer, and not at all while
  one comes. An arm of `select` for a socket that can take more would do without the 20 ms.
  The lookup of a name is the system's, and blocks: it is a call on a thread, `heavy
  find(...) within:`, so it has a deadline too, and holds no worker.
- **Bodies in pieces.** `next` wants the whole request in the session, and refuses a larger
  one with 413. `next_head` wants the head only: the program then reads the body with
  `read`, or has it whole with `take`. An answer in pieces is `begin`, `send` and `finish`,
  with a length when the program knows it, else in chunks. What is left unread is read
  away before the next request, up to 64 KiB; for more, or for a client that still waits
  to hear whether to send, the connection is closed. An answer that is not finished is
  cut, and nothing follows it. The client has the same `read`, after `open`.
- **The session has a model** (`TestRunSessionModel`): conversations made by chance, cut
  anywhere, whose answers are known; some fifty requests that have to be refused, most of
  them because two servers could read them in two ways; and damaged conversations, which
  have to be answered the same whole and in pieces, and never where Go reads another
  request. It found a method of four letters with an H taken for HEAD, HTTP/1.1 with no
  Host, and `GET http://a.org/b` not taken for `/b`.
- `internal/testdata/net/pick` is a room of light tasks that hear their client and each other.
- `internal/testdata/net/crowd` has eighty tasks that wait on sockets, on 1, 2 and 8 workers.

## Races

Each has a test that forces it, with `BZ_POINT(name)` of stage 2b: a thread is held
at one point until another has passed a second one.

| | What can happen | What prevents it | The forced order |
|---|---|---|---|
| R1 | The event comes after the read found nothing, and before the task parks | The mark is `Try` again when step 4 looks, under the lock | Hold the reader after its call; send; let the event through; go on. It must read, not wait |
| R2 | The event comes after the ticket is written, and before the task has left its frames | Who wakes a task that still runs marks its wait, and its worker sees that before it puts it aside | Hold the worker between the two; let the event through |
| R3 | The last bytes and the end come in one event | `Over` stays | Send and end together, before the event is asked for. The end must come within 10 ms |
| R4 | An event comes for a socket that was closed, in a slot that has another now | The generation, under the same lock as the mark. With two steps, a late end would mark the new connection | Hold the source with its events; close; accept into the same slot; go on. The new one keeps its mark |
| R5 | The deadline and the event come together | One of them claims the wait. If the time won and the mark is `Try`, the call tries once more | Hold each in turn before the claim |
| R6 | The event took the ticket out; the task woke by its deadline, ended, and its memory is another task's | A ticket has the number of the wait: a wrong one wakes nobody | Hold the event between taking the ticket and waking; let the task end and another start in its place |
| R7 | Close while someone waits | Close takes the ticket and wakes it | Park; close from another task. `Stale` within 10 ms, not at the deadline |
| R8 | Close while someone is in a system call; the number is given to another connection | The last to leave closes the descriptor | Hold the reader before its call; close; accept; go on. It must get `Stale` and take no byte of the new one |
| R9 | Two close at once | The generation: the second finds another | Hold the first after its lock |
| R10 | A task is queued while the last worker goes to sleep in the source | Stage 2b's rule for sleeping; and a wake sent before the wait begins is kept by the source | Hold the worker after its last look; queue; go on. It must not sleep |
| R15 | A worker is woken as it goes to sleep in a source, and one who only asks that source finds the wake | Who asks and finds one, while the source is taken, wakes it again | Hold the one who asks; let the worker claim the source; wake it; let the first go on, then the worker. It must not sleep |
| R11 | A worker finds someone asleep in every source and sleeps on its condition variable, while one of those leaves its source | Who leaves it is awake, and takes a source again before it sleeps. If its task is long, the watcher | Hold the one that leaves; let the other sleep; send. Answered within 5 ms |
| R13 | All go to sleep while one still asks another's source: its worker finds it taken, and sleeps elsewhere | A source counts as taken only by who sleeps in it; the system lets one ask while another sleeps | Hold one that asks; let its worker go to sleep; go on; let all sleep; send. Answered at once |
| R14 | A worker is woken by where it slept, but it has woken by itself and sleeps in another source | The place is part of the state that the waker swaps: it wakes the source it read there. That one gets a wake for nothing, at worst | Hold the waker after its swap; let the worker wake by an event and sleep elsewhere |
| R12 | The slot is full of waiting connections (`Full`), and their edge is gone | An accept always tries first when the mark is `Try`, and `Full` leaves it `Try` | Fill the table; connect; free one; accept |
| R12 | No slot is free, but someone is at a closed connection that gives way: it ends, and its slot is free a moment later | Who asks for a slot looks again until nobody is at such a one, which is 16 reads at most | Fill the table; close one; hold who ends it; connect. It must not be `Full` |

R3, R4 done in two steps, and R14 were found in the prototype: the first by a test,
the others by TSan and reading. So was R8's little sister: where each wait is armed,
the arming must come *before* the ticket is written, since after it another task may
have closed the socket.

## Invariants

| Where | Invariant |
|---|---|
| A slot | All of it is read and written under its lock, which is never held over a system call that can wait, nor while another slot's lock or a queue's is taken |
| `mark` | `Dry` is written only before a system call, so an event during the call or after it is never wiped. In a registered slot `Dry` with no call under way means that an event is still to come |
| `who` | Only the task that keeps the side busy writes it, and there is at most one. Who takes it out, under the lock, is the only one to wake it |
| `busy` | While a side is busy the descriptor is open and is this slot's |
| `gen` | Raised once, by close, under the lock. No event, ticket or `Conn` from before it changes anything after it |
| A ticket | A task and the number of its wait. Waking is done with no slot's lock held, and only for the wait of that number, not yet claimed |
| A source | At most one asks it at a time, and at most one sleeps in it; both at once does no harm, since an event only ever says "look". If all workers sleep, one sleeps in each source. If one is awake, no source is left alone for much more than 2 ms: the watcher asks it |
| The free list | A slot is in it when its descriptor is closed, no side is busy and it is in no closing line |

## What stage 2b must provide

Names are proposals. The sockets call these and touch nothing else of the scheduler.

1. **A numbered wait.** `Ticket ticket(Frame*)` begins a wait of this task and
   gives its slot and a number that is never used twice for it. `claimed` belongs
   to that number.
2. **`void aside(Frame*, Ticket, deadline)`**: the task leaves until the ticket is
   woken or the deadline passes, which may both be so already: the ticket may be woken
   before `aside` is called, or before the task has left.
3. **`void wake(Ticket)`** from any thread, workers or not: queues the task if the
   ticket's wait is the present one and nobody claimed it; else nothing. For a
   heavy task or `main` it signals its condition variable. **`wake(Ticket*, n)`**
   queues many and wakes at most one worker.
4. **Why it woke**: an event or the deadline, for step 5.
5. **A place in the idle loop.** Where a worker would sleep, it claims a source
   (`sock::claim`), sleeps there (`sock::sleep`), and leaves it (`sock::leave`). With
   none to claim it sleeps on its condition variable. `sock::look(false)` never waits:
   every 61 tasks, and before stealing. `sock::look(true)` asks the others' sources:
   after stealing found nothing.
6. **Waking a worker** by where it sleeps: up, on its condition variable, in source
   k, woken. All of that is one atomic word, k included (R14). The one that wakes
   *swaps* it, so that a wake is never lost, and calls `sock::rouse(k)`.
7. **`give_way(Frame*)`**: put me at the end of the queue. A client that always has
   something to read would never wait, and hold its worker. The sockets call it
   after 64 operations in a row that did not wait.
8. **The watcher** calls `sock::left_alone()` each millisecond, which asks the sources
   nobody asked and wakes the tickets it finds. So it must be able to queue tasks
   though it is no worker, on one that sleeps or gets on, never on one that is held.
   It rests when every worker sleeps. The
   timers of a worker that is held need the same care: with a wheel for each
   worker, nobody looks at that one's.
9. **When to wake a second worker: to be tried.** The plan wakes one as soon as a
   queue has more than one task. Waking only when the queue holds more than 1 ms of
   work, by the mean time of the last tasks, gave with tiny answers on the Mac:

   | | k/s | 99% under, us | CPU for an answer, us |
   |---|---|---|---|
   | 50 connections: at once | 215 | 328 | 15.8 |
   | 50 connections: after 1 ms of work | 388 | 164 | 2.6 |
   | 1,000 connections: at once | 214 | 5,240 | 16.2 |
   | 1,000 connections: after 1 ms of work | 220 | 5,510 | 14.9 |

   The price is up to 1 ms of waiting where a worker was free, and a mean says
   nothing of the one long task: the watcher must see that one. On Linux it gains
   nothing and loses nothing clear: 3,426k against 3,257k with 50 connections, 3,636k
   against 3,752k with 1,000, 508k against 518k with 20 us of work, and the same worst
   time. So it is a constant of the platform: on for macOS, off elsewhere. It is
   measured again on the real scheduler.
10. **`BZ_POINT`**, which the tests above use.
11. **Workers started** from a call that is not `go light`.
12. **`net.accept`, `read`, `write` and `connect` with a deadline are waits** for the
    functions that decide which code becomes a state machine (`waits` in waits.go,
    lightwait.go): `CallInfo.NetWithin` is not nil. A `ready` arm gives its slot a
    ticket beside those of the channels.

Two faults of the prototype's own workers, worth a forced test in 2b:

- A worker put itself in the list of sleepers and *then* stopped counting as one
  that searches. Who woke it in between had its mark wiped, the count stayed one
  too high for ever, and nobody was woken again before a deadline. It must stop
  searching first.
- A worker back from the source set its state to "up" with no regard for a wake
  that had come at the same time, and then waited for that wake for ever.

## Still open

- Few busy clients that are all in one source (see the second round): a free worker
  could ask the others' sources sooner than after 100 us.
- How many events to take at once.
- The time of a real network, and of clients on another machine.
