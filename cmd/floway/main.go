package main

import (
	"fmt"
	"os"

	"github.com/XiaoMengXinX/Floway-Go/internal/server"
)

func main() {
	if err := server.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
