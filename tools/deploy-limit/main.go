// Command deploy-limit waits for Bot restart readiness before a Linux source
// deploy and prints the registered health deadline for the next daemon.
package main

import (
	"context"
	"fmt"
	"os"

	"github.com/sainteye/clawdline/internal/adapters/release/updater"
	"github.com/sainteye/clawdline/internal/domain/capacity"
)

func main() {
	if len(os.Args) == 2 {
		updater.Env{StateDir: os.Args[1]}.WaitForBotRestart(context.Background())
	}
	fmt.Println(capacity.Default(capacity.DeployHealthLimit))
}
