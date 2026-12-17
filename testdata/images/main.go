package main

import "reflect"

func box(x int) any { return x }

func Run() int {
	c := make(chan int)
	var send chan<- int = c
	if reflect.TypeOf(send) == reflect.TypeOf(c) {
		return 0
	}
	m := map[int]int{0: 41}
	any(m).(map[int]int)[0]++
	return box(m[0]).(int)
}

func main() { Run() }
