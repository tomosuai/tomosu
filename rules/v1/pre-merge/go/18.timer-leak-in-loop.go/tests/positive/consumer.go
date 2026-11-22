package shop

import "time"

func consume(msgs <-chan string, handle func(string)) {
	for {
		select {
		case m := <-msgs:
			handle(m)
		case <-time.After(30 * time.Second): // expect-finding
			return
		}
	}
}

func heartbeat(send func()) {
	for range time.Tick(time.Second) { // expect-finding
		send()
	}
}
