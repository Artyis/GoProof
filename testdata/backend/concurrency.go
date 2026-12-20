package backend

import "sync"

// proof:concurrent
func Race() {
	x := 0
	go func() { x++ }()
	x++
}

// proof:concurrent
func Deadlock() {
	ch := make(chan int)
	ch <- 1
}

// proof:concurrent
func DoubleLock() {
	var mu sync.Mutex
	mu.Lock()
	mu.Lock()
}

// proof:concurrent
func Unbalanced() {
	var mu sync.Mutex
	mu.Unlock()
}

// proof:concurrent
func Closed() {
	ch := make(chan int, 1)
	close(ch)
	ch <- 1
}

// proof:concurrent
func MissingDone() {
	var wg sync.WaitGroup
	wg.Add(1)
	wg.Wait()
}

// proof:concurrent
func ExtraDone() {
	var wg sync.WaitGroup
	wg.Done()
}

// proof:concurrent
func Leaked() {
	var mu sync.Mutex
	mu.Lock()
}
