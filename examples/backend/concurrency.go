package backend

import "sync"

// proof:ensures result == 2
func Counter() int {
	var mu sync.Mutex
	done := make(chan struct{}, 2)
	x := 0
	go func() {
		mu.Lock()
		x++
		mu.Unlock()
		done <- struct{}{}
	}()
	go func() {
		mu.Lock()
		x++
		mu.Unlock()
		done <- struct{}{}
	}()
	<-done
	<-done
	return x
}

// proof:ensures result == n
func Relay(n int) int {
	ch := make(chan int)
	go func() { ch <- n }()
	x := <-ch
	return x
}

// proof:concurrent
func Publish() {
	var mu sync.Mutex
	mu.Lock()
	defer mu.Unlock()
}

// proof:ensures result == 2
func Joined() int {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var x int
	wg.Add(2)
	go func() {
		defer wg.Done()
		mu.Lock()
		defer mu.Unlock()
		x++
	}()
	go func() {
		defer wg.Done()
		mu.Lock()
		defer mu.Unlock()
		x++
	}()
	wg.Wait()
	return x
}
