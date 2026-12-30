package fuzz

import (
	"fmt"
	"math/rand/v2"
	"strings"
)

// GenCrowd makes a program where many tasks run at once: pools of workers that
// pass numbers from channel to channel, servers they all ask, children they
// start and join, and waits that time out. Where GenTasks tests what a task
// keeps across a wait, this tests the scheduler: who is woken, in what order, on
// which thread. What the program prints is a sum over all the numbers, of
// functions of each alone, so no order changes it.
func GenCrowd(r *rand.Rand) Tree {
	g := newMaker(r, crowdRules)
	stages := 1 + r.IntN(3)
	var fields, makes, names, shuts, pools, workers string
	channel := func(name, of, most string) {
		typ := g.fill("Chan[" + of + ", max " + most + "]")
		fields += "  " + name + ": " + typ + "\n"
		makes += "  let " + name + ": " + typ + " = chan() else |e| fail Start(e)\n"
		names += name + ", "
		if name != "silent" {
			shuts += "  d." + name + ".close()\n"
		}
	}
	pool := func(name, task, next string) {
		g.set("name", name, "task", task, "next", next)
		pools += g.fill("$pool")
	}
	last := "collect(d)"
	for s := stages - 1; s >= 0; s-- {
		size := fmt.Sprint(2 + r.IntN(100/stages-1))
		pool(fmt.Sprintf("last%d", s), fmt.Sprintf("closer%d", s), last)
		pool(fmt.Sprintf("work%d", s), fmt.Sprintf("worker%d", s), fmt.Sprintf("last%d(1, d)", s))
		last = fmt.Sprintf("work%d(%s, d)", s, size)
		g.set("s", fmt.Sprint(s), "t", fmt.Sprint(s+1), "size", size)
		workers += g.fill(crowdWorker)
		channel(fmt.Sprintf("e%d", s), "U8", "1")
	}
	pool("feed", "feeder", last)
	pool("serve", "server", "feed(1, d)")
	for s := range stages + 1 {
		channel(fmt.Sprintf("c%d", s), "U32", "$most")
	}
	channel("asks", "Ask", "$most")
	channel("silent", "U8", "1")
	g.set("fields", fields, "make", makes, "names", strings.TrimSuffix(names, ", "), "shuts", shuts, "pools", pools, "workers", workers,
		"stages", fmt.Sprint(stages), "first", fmt.Sprint(1+r.IntN(4)), "numbers", fmt.Sprint(40+r.IntN(200)), "from", fmt.Sprint(r.IntN(1000)))
	return program("task_max = 1024\nlight_max = 4096\nchan_max = 1024\n", g.fill(crowdProgram))
}

var crowdRules = grammar{
	"most":  {"1", "1", "2", "7", "32"},
	"steps": {"$step", "$step\n    $step", "$step\n    $step\n    $step", "$step\n    $step\n    $step\n    $step"},
	// Each changes v by a function of v alone, and may take its time.
	"step": {"$short", "$short", "$short", "$short", "$short", "$short", "if v % $few == 0 { $short } else { v = mix(v, b: 3) }",
		"for i in 0..v % 4 { v = mix(ask(d, back, n: v), b: i) }", "v = herd(back, n: v)", "for _ in 0..$few$100 { v = mix(v, b: v % 97 + 1) }"},
	"short": {"v = mix(v, b: $1000)", "v = ask(d, back, n: v)", "v = ask(d, back, n: v)", "v = hand(back, n: v)", "v = mix(v, b: doze(d, ms: $3))",
		"v = either(d, back, n: v)"},
	"few": {"2", "3", "4", "5", "6"},
	"pool": {`
fn $name(left: U32, d: Desk) -> U32 or Bad {
  var g: Tasks[max 110] = tasks()
  var failed: Bad? = none
  for _ in 0..left {
    go light $task(copy(d)) in g else |e| {
      failed = some(Start(e))
      break
    }
  }
  var n: U32 = 0
  if failed == none {
    n = $next else |e| {
      failed = some(e)
      0
    }
  }
  if failed != none { shut(d) }
  g.join(within: 30000) else |e| fail Start(e)
  if failed is some(e) { fail e }
  return n
}
`, `
fn $name(left: U32, d: Desk) -> U32 or Bad
  recurses max 110 else TooDeep
{
  if left == 0 { return $next? }
  let t = go light $task(copy(d)) else |e| fail Start(e)
  var n: U32 = 0
  var failed: Bad? = none
  n = $name(left - 1, d) else |e| {
    failed = some(e)
    0
  }
  if failed != none { shut(d) }
  t.join(within: 30000) else |e| fail Start(e)
  if failed is some(e) { fail e }
  return n
}
`},
}

// crowdWorker is the task of a stage, and the one that closes what it sends to.
const crowdWorker = `
fn worker$s(d: Desk) {
  let back: Chan[U32, max 1] = chan() else |_e| {
    shut(d)
    return
  }
  while true {
    var v: U32 = d.c$s.recv(within: 30000) else |e| {
      if e == Timeout { shut(d) }
      break
    }
    $steps
    d.c$t.send(v, within: 30000) else { shut(d) }
  }
  back.close()
  d.e$s.send(1, within: 30000) else { d.e$s.close() }
}

fn closer$s(d: Desk) {
  for _ in 0..$size {
    let _ = d.e$s.recv(within: 30000) else |e| {
      if e == Timeout { shut(d) }
      break
    }
  }
  d.c$t.close()
}
`

const crowdProgram = `type Desk {
$fields}

type Ask {
  n:    U32
  back: Chan[U32, max 1]
}

error Bad { Start(TaskError), Lost(ChanError), Short, TooDeep }

fn main(sys: System) -> Exit {
  let n = run() else |e| {
    sys.stderr.write_line(describe(e))
    return Exit.Failure
  }
  sys.stdout.write_line(describe(n))
  return Exit.Success
}

fn run() -> U32 or Bad {
  let d = desk()?
  return serve($first, d)?
}

fn desk() -> Desk or Bad {
$make  return Desk { $names }
}

fn shut(d: Desk) {
$shuts}

fn collect(d: Desk) -> U32 or Bad {
  var sum: U32 = 0
  var seen: U32 = 0
  while true {
    let n = d.c$stages.recv(within: 30000) else |e| {
      if e == Closed { break }
      fail Lost(e)
    }
    sum = (sum + n % 1000000) % 1000000007
    if seen < 1000000 { seen = seen + 1 }
  }
  d.asks.close()
  if seen != $numbers { fail Short }
  return sum
}

fn feeder(d: Desk) {
  for i in 0..$numbers {
    d.c0.send(i * 7919 % 100003 + $from, within: 30000) else { d.c0.close() }
  }
  d.c0.close()
}

fn server(d: Desk) {
  while true {
    let a = d.asks.recv(within: 30000) else |e| {
      if e == Timeout { d.silent.close() }
      break
    }
    a.back.send(mix(a.n, b: 77), within: 30000) else { a.back.close() }
  }
}

fn mix(a: U32, b: U32) -> U32 { return (a % 65536) * 31 + b % 65536 }

fn lost(e: ChanError) -> U32 {
  return if e == Timeout { 1 } else { 2 }
}

fn never(e: TaskError) -> U32 {
  return if e == Timeout { 3 } else { 4 }
}

/// Asks a server, which answers on a channel of the caller's.
fn ask(d: Desk, back: Chan[U32, max 1], n: U32) -> U32 {
  d.asks.send(Ask { n, back }, within: 30000) else |e| return lost(e)
  return back.recv(within: 30000) else |e| lost(e)
}

/// A task of its own for one number.
fn hand(back: Chan[U32, max 1], n: U32) -> U32 {
  let t = go light child(back, n) else |e| return never(e)
  let got = back.recv(within: 30000) else |e| lost(e)
  t.join(within: 30000) else |e| return never(e)
  return got
}

/// A group of tasks for one number.
fn herd(back: Chan[U32, max 1], n: U32) -> U32 {
  var g: Tasks[max 3] = tasks()
  var failed: U32 = 0
  for i in 0..3 {
    go light child(back, n: n % 1000 + i) in g else |e| { failed = never(e) }
  }
  var sum: U32 = failed
  for _ in 0..3 {
    let got = back.recv(within: 30000) else |e| lost(e)
    sum = (sum + got % 1000003) % 1000003
  }
  g.join(within: 30000) else |e| return never(e)
  return sum
}

/// Waits for what never comes.
fn doze(d: Desk, ms: Int in 0..=5) -> U32 {
  let _ = d.silent.recv(within: ms) else |e| return lost(e)
  return 9
}

/// Either of two channels, one of which is silent.
fn either(d: Desk, back: Chan[U32, max 1], n: U32) -> U32 {
  d.asks.send(Ask { n, back }, within: 30000) else |e| return lost(e)
  var tries: U32 = 0
  while tries < 30000 {
    tries = tries + 1
    select within: 2 {
      d.silent -> |x| { return x }
      d.silent closed -> { return 8 }
      back -> |x| { return x }
      back closed -> { return 7 }
      timeout -> { continue }
    }
  }
  return 6
}

fn child(back: Chan[U32, max 1], n: U32) {
  back.send(mix(n, b: 5), within: 30000) else { back.close() }
}
$pools$workers`
