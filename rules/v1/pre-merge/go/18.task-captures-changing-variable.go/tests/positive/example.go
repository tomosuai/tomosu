package jobs

func process(ids []string) {
	for _, id := range ids {
		go func() { // expect-finding
			handle(id)
		}()
	}
}

func handle(string) {}
