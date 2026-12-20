package main

func drainScreenInput(commands <-chan string, limit int, apply func(string)) {
	for range limit {
		select {
		case command, ok := <-commands:
			if !ok {
				return
			}
			apply(command)
		default:
			return
		}
	}
}
