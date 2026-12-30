# How light tasks work

For who changes the compiler or its runtime. What a program sees is in section 13 of
[SPEC.md](../SPEC.md). `go heavy f(x)` runs on a thread, `go light f(x)` on a
scheduler of our own; both have the same channels, `select` and join.

A light task is a state machine that our compiler makes. A mistake there gives a
wrong number and no crash, and a mistake in the scheduler shows once in a million
runs. So this page says for each rule what checks it.

## The state machine

`internal/emit/light*.go`. The emitter hands over each statement with the
variables it reads and writes, as a tree: declarations, branches, loops, leaves,
waits. Nothing is decided on the text of the C++. A backward pass over the tree
says what is needed after each wait; a variable whose address was taken counts as
needed while what holds the address is, and when in doubt a variable is kept.

| A variable | Where it goes |
|---|---|
| No wait follows in its block | A C++ local, as in an ordinary function |
| A wait follows, but it is not needed after one | Room on the worker's stack |
| Needed after a wait | The frame |

- *A wait* is `state = 3; return; case 3:` in one `switch` around the body: C++
  allows a `case` inside loops and branches, so these keep their shape.
- *Owned handles* are released by hand, once, on each way out of their block: its
  end, `return`, `fail`, `break`, `continue`.
- *Parameters* are members of the frame from start to end, needed or not, so a
  list taken as `sink` is released on every way out.
- *`inout`, `set` and View parameters* are kept as addresses. A frame never
  moves; what they point to is then needed too.
- *A loop with no wait in it that touches the frame* becomes a function of its
  own (docs/slow.md).
- *Recursion through a wait* is refused (`C027`): such a frame would hold itself.
  `recurses max N` makes N frames possible later. Recursion that does not wait is
  unchanged.
- *A waiting function used by both kinds* is emitted twice. Ordinary functions
  are what they were, byte for byte.
- *Debugging.* After a wait a backtrace shows the innermost function only. A
  function a debugger can call prints each task's calls with their lines.

**What finds a mistake.**

1. Test builds overwrite, at every wait, all that is not kept: locals, and room
   in the frame that others share. ASan is told of that room too. A count of the
   handles held stops a task that releases one twice or never.
2. Every project with tasks runs as light and as heavy, with 1, 2 and 8 workers
   (`TestLightAndHeavy`).
3. `blaise fuzz -tasks` makes programs of tasks that wait in every kind of place
   and compares the two.

The emitter can make seven mistakes on purpose: a loop's variable not kept, a
release left out, one made twice, two live values in one place, a
stale `inout` address, a stale view, a stale reference to an element. Both the
fixture (`TestSeededMistakes`) and made programs (`TestMadeFindsMistakes`)
find all seven. Of the first six, tried with the overwriting turned off, three
passed every test the fixture then had under ASan and UBSan: the release left
out, the stale address and the stale view.

## The scheduler

It is `namespace task` and `namespace light` of `internal/emit/runtime`. One worker
per core, on threads started by the first `go light` or the first `parallel for`. `main` and heavy tasks are not
workers: they wait on a condition variable. Each worker has a queue of 256 ready
tasks, a place for the task it woke last, and a wheel of deadlines. One shared queue
takes what overflows and what comes from outside the workers.

- **Next task:** the one just woken (at most 3 in a row), the own queue, the
  shared queue, then stealing. The shared queue and all wheels are also looked at
  every 61 tasks, so that neither starves.
- **The shared queue:** a worker takes its part of it at once, 129 tasks at most,
  under one lock (`batch`). At the 61st task it does so before it asks the sockets,
  whose tasks would fill its queue. While tasks wait there, half of a worker's
  queue is kept free for the next batch: what came since the last one goes to
  the end of the shared queue, in groups of 49 or more unless the queue is full
  (`put_back`). None that
  came before loses its place. So with one worker no task waits for more than
  1.3 turns of each of the others, with 200 to 5,000 tasks that are all ready
  again at once (`turns of many`). It was 41 and more, as long as the test ran.
- **Giving way:** a task whose waits all succeed at once would never leave its
  worker. After 128 of them it goes to the end of the queue.
- **Stealing:** half of the queue of a victim, starting at a random one. At most
  half of the workers that are awake search at once. The last to stop searching
  because it found work wakes another. The place for the task just woken is
  stolen from last, and only if the task is still there a few microseconds later.

What each atomic operation relies on, and the tests that force its two orders
(`TestForcedOrders`; the names are those of `testdata/sched.cpp`):

| Where | Invariant | Forced |
|---|---|---|
| The own queue: `head` and `tail` | Only the owner writes `tail`, after the slot. Who takes tasks, the owner too, reads the slots and then moves `head` by CAS; if it fails, what it read is thrown away. A slot is written again only after `head` has passed it, so who read it too late fails | thief too late, sent back and taken |
| The word of a wait: its number and how it stands | A task is in at most one queue, and only while no one runs it. It begins a wait (`On`) while it runs; once it has come out of its frames the worker turns `On` into `Parked` by CAS. Who wakes it ends the wait by CAS: only one that found `Parked` queues the task. If the worker's CAS fails, the worker queues it. A thread does the same before it sleeps | woken before parked, woken after parked, parked while woken, woken before it parks |
| The number in it | It is never used again for that task or thread, and the memory is never freed. Who wakes names it, so one who comes too late wakes no later wait and no other task | late for another task, late for another wait |
| A line of a channel | Who waits looks once more with the channel's lock held and lists itself before letting go | sent before listed, ended before listed; the first for a thread too |
| Several who wake | A `select` is in several lines, and a deadline may pass meanwhile: the first to end the wait wakes it, the others go on to the next in line | message before deadline, deadline before message |
| A `select` that takes another arm | It was woken for something it leaves: it wakes the next in that line | select takes another |
| A thread going to sleep | It turns `On` into `Parked` with its lock held; who finds `Parked` takes that lock before it signals | woken while dozing, woken before asleep |
| A worker going to sleep | It counts itself idle, then looks at every queue again. Who queues a task does it in the other order. One of the two sees the other (all sequentially consistent) | queued before the last look, asleep before the look for sleepers |
| Where a worker sleeps, or that it was woken | One field under the lock of the beds. Who wakes it reads the place and writes "woken" in one step, and then signals that place. It stops counting as one that searches before it is listed, writes nothing over "woken" when it comes back by itself, and leaves the list by its own hand only if it was not woken | woken before it sleeps, woken while it comes back, asleep elsewhere |
| A new deadline | One sleeping worker, the keeper, sleeps until the soonest deadline. It writes down which, then looks at the wheels again; who adds a deadline does it first, then looks at what the keeper wrote | deadline added before the last look, deadline added while asleep |
| The timer of a task, which stays in its wheel between waits | Who begins a wait writes its deadline, then its number, then looks what the timer lies in the wheel for: only if that is later, or nothing, does it put it in. Who takes it out says so first, then reads the number and then the deadline, and puts it back if that is to come. So one of the two sees the other, and no wait is ended by the deadline of one before | waits again as the timer comes out, the timer comes out as it waits again, a shorter wait after a long one |
| The watcher going to rest | It says so, then looks for a worker that is awake. A worker that wakes counts itself awake first, then looks whether the watcher rests | woken while the watcher goes to rest |
| What the watcher takes from a queue | As a thief does: read the slots, then move `head` by CAS | handed on and taken |
| A join and the end of its task | Both under the lock of the task's slot: the slot is freed by one of them, once. The checker allows one join (`C022`); a second finds that the slot is no longer its task's, and traps | ended before abandoned, ended after abandoned, joined twice |

| A group: how many of its tasks have not ended | Under the group's lock. A task ends by giving back its frame, then its slot, then its place in the group: so where the group has room, there is a frame and a slot too. The last to leave wakes who joins, or gives the group back if it was abandoned | group ended before listed, group ended before abandoned, group left while joined, group ended after abandoned, group has room |

`TestBrokenRules` breaks the scheduler in sixty ways, one rule at a time, and
a forced order shows each. So the orders are really reached.

### Forcing rare orders

Running a race often does not find it. The steps of the queue, of parking and
waking, of the timers and of going to sleep have a `BZ_POINT(name)`, which is
nothing unless the tests define `BZ_POINTS`. It has two uses:

- *By hand:* a test holds one thread at a named point until another has done its
  part.
- *By seed:* each point yields, spins or sleeps as a seeded generator says
  (`TestSchedulerStress`, under TSan, under ASan and UBSan, and as a release).
  A seed makes a failure likely again, not certain, as the threads still run
  freely.

Neither shows what weak memory order alone allows. For that there are TSan and the
M4, whose order is weaker than x86's.

### Many tasks at once, in the fuzzer

A third of the programs of `blaise fuzz -tasks` run many light tasks together
(`gencrowd.go`): pools that pass numbers from channel to channel, servers they all
ask, children they start and join, and waits that time out. What such a program
prints is a sum over all numbers, so no order changes it, and heavy and light are
compared as before.

### The memory of tasks and groups

Slots of tasks, frames and channels are in tables (`Rows`) as large as project.toml
and the groups say. A slot is made when it is first taken and then used again, so a
table takes memory only as far as it was ever used. 60,000 tasks at once of a function that
keeps 1.5 KB take 0.4 s on the M4, from their start to the end of the last.

A group is a channel's state with no channel (`Crew`): `len` is how many tasks are in it,
it is closed when it is joined, and closed and empty is what the joiner waits for. The slot
of a task is the same, of one task and closed from the start, so tasks, groups and calls on
a thread end, are joined and are abandoned in one way. A group is on the heap and never
freed, but used again, as who comes to wake may be late.

What a function keeps across waits is measured by the emitter (`lightsize.go`) from
Blaise's types, for `blaise summary`: 1,556 bytes said where the compiler makes
1,544.

### Channels

Each has a lock and two lines, of who waits for something to come out and of who
waits for room. A message wakes the first in line who can use it, closing wakes all.
A `select` holds one lock at a time, so no order of locks is needed. Heavy and light
tasks wait in the same lines.

What a call waits for is written once for both: `Receiving`, `Sending`, `Joining` and
`Calling` say how to look, where to stand in line and what to do when the time is up.
`task::wait_for` asks them on a thread, `light::wait_for` in a light task.

### Timers

Every wait has a deadline, and nearly none is reached. Each worker has a wheel in
milliseconds, where adding and removing cost the same however many there are. A task
has one timer, in its slot, which stays in its wheel when the wait is over and serves
the next one too: a wait costs no lock of a wheel unless it ends before the time the
timer lies there for. When that time comes and the task has a later deadline by then,
the timer goes back in for it. A deadline is never early.

### The watcher

It is a thread that looks at the workers every millisecond while one is awake, and
rests when all have slept for 10 ms.

- A worker that is in the same step as a millisecond before is held. What it has
  queued goes to the shared queue, and another worker is woken for it.
- It wakes the tasks whose deadline no worker saw in time, and those of a source
  that no one asked. So with every worker held no wake is lost, only late.
- If anything is queued while a worker sleeps, it wakes one.
- It runs no task itself, and starts another thread when all are held.

### Spare threads

A long calculation cannot be put aside. When every worker has been in the same step
for 5 ms (`BZ_HELD`) and something is queued, the watcher *relieves* the one held
longest: another worker, with a queue and a wheel of its own, takes its post. The
held one finishes its step, hands on its queue and waits to take over from the next
that is held. So as many workers have a post as there are cores, and a thread is
started only when none waits. The array of workers has room for `task_max` more; one
with no post is counted apart from the idle ones, since no task and no loop may wake
it, and its wheel is looked at as before. A worker's part of the shared queue is by the
number of posts, whatever the number of threads.

| Rule | Forced |
|---|---|
| The watcher sets `relieved` with the lock of the beds held, and only when no worker sleeps. The held one looks at it between two tasks. It may have ended its task by then and be about to sleep: a wake that it gets is passed on | relieved too late |
| Who leaves hands on its queue, counts itself in the reserve, looks for work and wakes another: those with a post may all sleep, or never look at the queue of another | leaves a task to a sleeper, leaves a task to the busy |
| Who left is the first to take over again | spare takes over |
| It may hold a batch of the shared queue. The watcher and thieves take from it while it is held, and it hands on the rest when it leaves | leaves a batch |
| In a loop it takes no other part, and the loop asks for another worker | relieved in a part |
| With a thread in reserve no worker is idle, so those in a loop are still told of a task | in a held queue with a spare |
| Only a queued task is a reason to relieve, not a loop that could use more workers | no spare for a loop |

200 tasks that wake every 2 ms, beside 12 calculations of a tenth of a second or more
on 4 workers, on a busy M4: the worst was 113 to 153 ms late, and 616 to 699 with no
spare threads. Passing messages costs what it did.

C code that may block is refused before that (`internal/check/mayblock.go`), so a
spare thread is for calculations.

### Calls on a thread

`heavy f(x) within: ms` puts `f`, its arguments and then its result in a `Call`, in
memory of its own: nothing of it is in the caller's frame, which may be gone. It runs
in a slot of the table of tasks, as `go heavy` does, on a thread (`Hand`) that is kept.
Both kinds of caller, a thread and a light task, wait first for a slot and then for the
end, with one deadline.

| Rule | Forced (`heavy: ...`) |
|---|---|
| The end of a call empties its slot with the lock held, as the end of a task does. A caller about to be parked looks once more with the lock, and one that is parked is woken | answered before a task is parked, before a thread sleeps, after parked |
| Who has the result is decided once, with that lock: the caller marks the slot as left, or the thread empties it. What the caller left the thread drops | answered at the deadline, after the deadline |
| A slot that comes free is given to who waits longest and is not counted as free in between, so no one overtakes. One whose deadline ended its wait is passed over | waits for a thread, free at the deadline |
| With no slot in time the function never runs, and its arguments are dropped | no thread in time |
| A thread counts as free before its slot does. So there are never more than `task_max`, and a call that follows another finds the same one | threads are kept |
| What `f` was given and did not take is released on the thread, since that may block | arguments go on the thread |

### When a second worker wakes

That is decided in one place, `rouse`: at once, unless one searches already. On
macOS (`BZ_WAKE_AFTER`) a worker that has less than 1 ms of work queued, by the mean
time of its last tasks, does it itself, until the watcher finds something queued.
What comes from outside the workers wakes one at once everywhere.

| Pairs that send to and fro, work for each message | M4, at once | after 1 ms | Linux, 12 workers, at once | after 1 ms |
|---|---|---|---|---|
| 2, none | 14,999k/s | 16,286 | 14,506 | 14,348 |
| 8, none | 33,128 | 32,716 | 46,399 | 41,691 |
| 2, 2 us | 791 | 946 | 867 | 927 |
| 8, 2 us | 3,325 | 3,473 | 3,591 | 3,625 |
| 4, 20 us | 192 | 198 | 195 | 198 |

On the Mac it gains up to 20%, with few tasks, and saves up to a third of the
processor's time. On Linux it lost up to 10% without work, so it is off there. Its
price is a worst wait that is 1 to 3 ms longer. Without the watcher's part in it, 8
pairs whose messages take no work stayed on one worker for good, and took 24 ms
where waking at once takes 5; now it is 7.

200 tasks that wake every 2 ms, while others hold 1, 4 or 8 of 12 workers for 20 ms
at a time, on Linux: the worst wait is 2 to 4 ms with the watcher and without it.
The thieves already take what a held worker has queued when another is free. The
watcher is for when none is, for the rule of 1 ms and for other places to sleep. On
the Mac the same program gives from 2 to 30 ms from run to run, so it shows nothing
there.

### The parts of loops

The workers also help with `parallel for` (section 9.1 of the SPEC). A loop is a
`light::Parts`: it says how many workers it wants, and `one` works on one part. The
rest of a loop is `namespace parts`. All of this is there only with `BZ_PARALLEL`,
which a program with a loop defines and which brings the scheduler with it.

- A loop wakes the workers it wants at once (`summon`), not one after the other.
- A worker goes to a loop that wants help before it searches (`help`), but looks at
  the queues first. After each part it looks for a task again, and leaves
  the loop if there is one; the loop then wants one more.
- The thread of the loop, `main`, a heavy or a light task, takes parts of its own
  loop only, so no other task's frames come on top of its own. It could do all of it
  alone: a worker that comes late costs time, and nothing else.
- A worker that finds no room for what a part gives leaves too. The loop asks for
  it again once half of the room is free.
- A light task with a loop holds its worker until the last part has ended. When
  it has none left to take, it waits for one part of each other worker at most.
- A part is a turn of its worker. A worker in one part for a millisecond is held
  to the watcher, as in a long task: what it has queued goes to the others.

| Where | Invariant | Forced |
|---|---|---|
| Work for a worker that helps | It counts itself in `helping`, then looks at the queues. Who queues a task and wakes no worker does so first, then looks at `helping` and sets `called`. One of the two sees the other | a task queued before one helps, a task in the queue of a held worker |
| Between two parts | It looks at its queue, the shared one and `called` | a task before the next part, a deadline behind parts |
| A loop when all go to sleep | It says what it wants, then looks for sleepers. A worker counts itself idle, then looks at what loops want | offered before the last look |
| Who left a loop | It is wanted again, if parts are left | a loop in a light task, back after there was no room |
| The end of a loop | It takes itself off the list, then waits until no worker is in it, both under the lock of the loops | no loop after its end |

`TestForcedPartOrders` forces them, and runs loops and tasks together under random
delays. `TestBrokenPartRules` breaks ten rules, and an order shows each.

How late a light task runs beside a loop, in microseconds
([behind.cpp](../bench/parallel/behind.cpp); M4, 10 workers, the machine in use with
a load of 8 to 14; 200 tasks, the middle one of three runs). A loop of `main` or of a
heavy task wants one worker less than there are, so one stays free. A loop of a
light task has them all:

| The loop is in | Parts of | Queued: median | 90% | worst | Deadline: median | 90% | worst |
|---|---|---|---|---|---|---|---|
| nothing | | 7 | 28 | 257 | 828 | 1,473 | 1,719 |
| `main` | 100 us | 7 | 26 | 86 | 995 | 1,855 | 3,644 |
| | 1 ms | 68 | 496 | 827 | 1,259 | 3,608 | 4,213 |
| | 10 ms | 6 | 97 | 4,548 | 934 | 1,766 | 8,127 |
| a light task | 100 us | 10 | 33 | 64 | 1,037 | 2,229 | 3,725 |
| | 1 ms | 103 | 401 | 878 | 2,040 | 4,056 | 9,390 |
| | 10 ms | 2,284 | 7,250 | 8,992 | 5,003 | 7,318 | 14,385 |

A queued task waits for the first worker that ends its part, so for one part at
most, and the system adds its own delays. A deadline is in whole milliseconds, and
only the watcher sees it when every worker is in a part: that adds one or two.

### Other places to sleep

`Elsewhere` is the one place in the idle loop where workers sleep in something else
than their condition variable: several at once, each in a source of its own, and who
wakes one says which source. The sources belong to no worker. The sockets give them
(`sock::places`; docs/light-network.md). `ticket`, `aside`,
`settle` and `late` are the waits of a task that is woken by something else than a
channel; `task::wake` works from any thread, before the task parks too, and `main`
and heavy tasks wait the same way with `task::open` and `task::sleep`.
