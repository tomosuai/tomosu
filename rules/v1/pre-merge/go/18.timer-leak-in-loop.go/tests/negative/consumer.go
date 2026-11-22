package shop

import "time"

func consume(msgs <-chan string, handle func(string)) {
	idle := time.NewTimer(30 * time.Second)
	defer idle.Stop()
	for {
		select {
		case m := <-msgs:
			handle(m)
			idle.Reset(30 * time.Second)
		case <-idle.C:
			return
		}
	}
}

func wait(done <-chan struct{}) {
	select {
	case <-done:
	case <-time.After(5 * time.Second):
	}
}
