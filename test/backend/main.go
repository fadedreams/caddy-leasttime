// Tiny test backend: backend -port 19001 -name a -delay 150ms
package main

import (
	"flag"
	"fmt"
	"net/http"
	"time"
)

func main() {
	port := flag.Int("port", 19001, "listen port")
	name := flag.String("name", "a", "name returned in the body")
	delay := flag.Duration("delay", 0, "delay before answering")
	flag.Parse()
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(*delay)
		fmt.Fprint(w, *name)
	})
	if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", *port), nil); err != nil {
		panic(err)
	}
}
