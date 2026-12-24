// Command maison saves an Omarchy setup and loads it on another machine.
package main

import (
	"os"

	"github.com/iwonderdesigns/omarchy-maison/internal/maison"
)

func main() {
	app := &maison.App{In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Env: os.Environ()}
	os.Exit(app.Run(os.Args[1:]))
}
