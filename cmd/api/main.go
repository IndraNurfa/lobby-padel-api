// Command api is the HTTP server role. M0 only ships a placeholder so that
// build, lint and test pipelines have something to run; the real server
// arrives in M1.
package main

import (
	"fmt"
)

func main() {
	fmt.Println(banner())
}

func banner() string {
	return "lobby-padel-api: skeleton (M0)"
}
