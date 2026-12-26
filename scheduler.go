package main

import (
	"go/ast"
	"go/types"
	"maps"
	"slices"
	"time"
)

// A clock component counts events in the corresponding goroutine. Scheduling
// order alone never establishes happens-before.
type vector [maxThreads]int

func (a *vector) join(b vector) {
	for i, t := range b {
		a[i] = max(a[i], t)
	}
}
func (a vector) before(b vector) bool {
	for i, t := range a {
		if t > b[i] {
			return false
		}
	}
	return true
}

type access struct {
	obj   types.Object
	at    vector
	write bool
	path  string
}
type message struct {
	at   vector
	data value
}
type channel struct {
	capacity int
	queue    []message
	// The kth receive precedes completion of send k+capacity.
	slots            []vector
	sends, closedAt  vector
	closed, disabled bool
}
type group struct {
	count int
	done  vector
}
type mutex struct {
	locked  bool
	release vector
}
type thread struct {
	started  bool
	pc       int
	at       vector
	temp     value
	received bool
}
type world struct {
	state
	threads  [maxThreads]thread
	groups   map[types.Object]group
	locks    map[types.Object]mutex
	channels map[types.Object]channel
	history  []access
	trace    []string
}

func (w world) fork() world {
	w.state = w.state.clone()
	w.groups = maps.Clone(w.groups)
	w.locks = maps.Clone(w.locks)
	w.channels = maps.Clone(w.channels)
	w.history = slices.Clip(w.history)
	w.trace = slices.Clip(w.trace)
	return w
}
func (w *world) record(v *engine, i int, o types.Object, write bool, path string) {
	at := w.threads[i].at
	for _, a := range w.history {
		if a.obj == o && (write || a.write) && !a.at.before(at) {
			v.fail(path, a.path, "data race on "+o.Name())
		}
	}
	w.history = append(w.history, access{o, at, write, path})
}

type scheduler struct {
	*program
	remaining int
	deadline  time.Time
}

func (v *engine) explore(f *ast.FuncDecl, s state, timeout time.Duration) {
	for o := range v.outputs.Variables() {
		if o.Name() != "" {
			reject("named results unsupported in concurrent functions")
		}
	}
	for _, x := range s.vars {
		if x.data != nil {
			reject("concurrent functions require scalar parameters and results")
		}
	}
	p := &program{v: v, cancels: map[types.Object]types.Object{}, resources: map[types.Object]string{}}
	p.compile(f.Body, true)
	w := world{state: s, groups: map[types.Object]group{}, locks: map[types.Object]mutex{}, channels: map[types.Object]channel{}}
	w.threads[0].started = true
	sc := scheduler{p, 20000, time.Now().Add(timeout)}
	sc.search(w)
	v.observe = nil
	v.trace = nil
	// Successful completion is itself a checked safety property.
	v.fail("true", "false", "concurrent safety")
}

func (sc *scheduler) current(w *world, i int) event {
	t := w.threads[i]
	if !t.started || t.pc >= len(sc.threads[i]) {
		return event{}
	}
	return sc.threads[i][t.pc]
}

func (sc *scheduler) search(w world) {
	sc.remaining--
	if sc.remaining < 0 || len(sc.v.checks) > 30000 || sc.v.script.Len() > 16<<20 || len(w.trace) > 128 || time.Now().After(sc.deadline) {
		reject("concurrent exploration budget exceeded")
	}
	progress, pending := false, false
	for i := range sc.threads {
		e := sc.current(&w, i)
		if e.kind == "" {
			continue
		}
		pending = true
		c := w.channels[e.obj]
		switch e.kind {
		case "select":
			if sc.choose(w, i, e) {
				progress = true
			}
			continue
		case "Wait":
			if w.groups[e.obj].count > 0 {
				continue
			}
		case "Lock":
			if w.locks[e.obj].locked {
				continue
			}
		case "send":
			if c.disabled {
				continue
			}
			if !c.closed && c.capacity == 0 {
				for j := range sc.threads {
					r := sc.current(&w, j)
					if r.kind != "receive" || r.obj != e.obj {
						continue
					}
					progress = true
					b := w.fork()
					tx, rx := &b.threads[i], &b.threads[j]
					tx.at[i]++
					rx.at[j]++
					tx.at.join(rx.at)
					rx.at = tx.at
					rx.temp = tx.temp
					rx.received = true
					tx.pc++
					rx.pc++
					b.trace = append(b.trace, sc.describe(i, e)+" <-> "+sc.describe(j, r))
					sc.search(b)
				}
				continue
			}
			if !c.closed && len(c.queue) == c.capacity {
				continue
			}
		case "receive":
			if len(c.queue) == 0 && !c.closed {
				continue
			}
		}
		progress = true
		b := w.fork()
		b.trace = append(b.trace, sc.describe(i, e))
		sc.v.trace = b.trace
		if e.kind == "if" {
			t := &b.threads[i]
			t.at[i]++
			sc.v.observe = func(o types.Object, write bool, path string) { b.record(sc.v, i, o, write, path) }
			cond := sc.v.expr(e.expr, b.state, nil).predicate()
			other := b.fork()
			other.threads[i].pc = e.arg
			other.path = sc.v.guard(b.path, "(not "+cond+")")
			t.pc++
			b.path = sc.v.guard(b.path, cond)
			sc.search(b)
			sc.search(other)
			continue
		}
		if sc.step(&b, i, e) {
			sc.search(b)
		}
	}
	if progress {
		return
	}
	sc.v.trace = w.trace
	if pending {
		for i := range sc.threads {
			if e := sc.current(&w, i); e.kind != "" {
				sc.v.trace = append(sc.v.trace, "blocked "+sc.describe(i, e))
			}
		}
		sc.v.fail(w.path, "true", "deadlock")
		return
	}
	for o, m := range w.locks {
		if m.locked {
			sc.v.fail(w.path, "true", "mutex left locked: "+o.Name())
		}
	}
}

func (sc *scheduler) step(w *world, i int, e event) bool {
	v := sc.v
	t := &w.threads[i]
	t.pc++
	t.at[i]++
	v.observe = func(o types.Object, write bool, path string) { w.record(v, i, o, write, path) }
	o := e.obj
	c := w.channels[o]
	switch e.kind {
	case "jump":
		t.pc = e.arg
	case "spawn":
		args := e.stmt.(*ast.GoStmt).Call.Args
		for j, param := range e.params {
			w.vars[param] = v.expr(args[j], w.state, nil)
		}
		w.threads[e.arg] = thread{started: true, at: t.at}
	case "group":
		w.groups[o] = group{}
	case "Add":
		g := w.groups[o]
		g.count += e.arg
		w.groups[o] = g
	case "Done":
		g := w.groups[o]
		if g.count == 0 {
			v.fail(w.path, "true", "negative WaitGroup counter "+o.Name())
			return false
		}
		g.count--
		g.done.join(t.at)
		w.groups[o] = g
	case "Wait":
		t.at.join(w.groups[o].done)
	case "mutex":
		w.locks[o] = mutex{}
	case "Lock":
		m := w.locks[o]
		t.at.join(m.release)
		m.locked = true
		w.locks[o] = m
	case "Unlock":
		if !w.locks[o].locked {
			v.fail(w.path, "true", "unlock of unlocked mutex "+o.Name())
			return false
		}
		w.locks[o] = mutex{release: t.at}
	case "make":
		w.channels[o] = channel{capacity: e.arg, slots: make([]vector, e.arg)}
	case "nil":
		w.channels[o] = channel{disabled: true}
	case "eval":
		t.temp = v.expr(e.expr, w.state, nil)
	case "unit":
		t.temp = value{data: &aggregate{fields: map[string]value{}}}
	case "pair":
		lhs := e.stmt.(*ast.AssignStmt).Lhs
		v.write(lhs[0], t.temp, &w.state)
		ok := "false"
		if t.received {
			ok = "true"
		}
		v.write(lhs[1], value{term: ok, boolean: true}, &w.state)
	case "assign":
		v.write(e.expr, t.temp, &w.state)
	case "send":
		if c.closed {
			v.fail(w.path, "true", "send on closed channel "+o.Name())
			return false
		}
		t.at.join(c.slots[0])
		c.slots = c.slots[1:]
		c.sends.join(t.at)
		c.queue = append(slices.Clip(c.queue), message{t.at, t.temp})
		w.channels[o] = c
	case "receive":
		t.received = len(c.queue) > 0
		if t.received {
			msg := c.queue[0]
			c.queue = c.queue[1:]
			t.at.join(msg.at)
			t.temp = msg.data
			c.slots = append(slices.Clip(c.slots), t.at)
			w.channels[o] = c
		} else {
			t.at.join(c.closedAt)
			if sc.resources[o] == "context" {
				t.temp = value{data: &aggregate{fields: map[string]value{}}}
			} else {
				t.temp = v.zero(o.Type().Underlying().(*types.Chan).Elem())
			}
		}
	case "cancel":
		if c.closed {
			return true
		}
		fallthrough
	case "close":
		if c.disabled || c.closed {
			v.fail(w.path, "true", "close of nil or closed channel "+o.Name())
			return false
		}
		if !c.sends.before(t.at) {
			v.fail(w.path, "true", "unsynchronized send and close on "+o.Name())
		}
		c.closed = true
		c.closedAt = t.at
		w.channels[o] = c
	case "update":
		v.update(e.stmt, &w.state)
	case "return":
		t.pc = e.arg
		if e.expr != nil {
			w.vars[v.outputs.At(0)] = t.temp
			v.returned(nil, w.state)
		} else if ret, ok := e.stmt.(*ast.ReturnStmt); ok {
			if len(ret.Results) != v.outputs.Len() {
				reject("expected explicit scalar return")
			}
			v.returned(ret.Results, w.state)
		} else {
			v.end(w.state)
		}
	default:
		reject("unimplemented event %s", e.kind)
	}
	return true
}
