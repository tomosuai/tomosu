package jobs

func process(ids []string) {
	for _, id := range ids {
		go func(id string) {
			handle(id)
		}(id)
	}
	go func() {
		handle("all")
	}()
}

func handle(string) {}
