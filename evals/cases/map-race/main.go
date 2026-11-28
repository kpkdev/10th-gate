package main

import "sync"

func main() {
	m := map[string]int{}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m["x"] = i
		}(i)
	}
	wg.Wait()
}
