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
	v := reflect.ValueOf(box)
	if v.Type().NumIn() != 1 {
		return 0
	}
	return v.Call([]reflect.Value{reflect.ValueOf(m[0])})[0].Interface().(int)
}

func main() { Run() }
