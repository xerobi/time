// Command timed is the xerobi/time supervisor: it configures, runs and monitors
// chronyd as an NTP + NTS server and keeps a multi-node cluster consistent.
package main

import (
	"fmt"
	"os"

	"github.com/xerobi/time/internal/app"
	"github.com/xerobi/time/internal/version"
)

const usage = `xerobi/time - NTP + NTS server on chrony

Usage:
  timed [run]        run the server (default)
  timed status       show sync state, upstreams, traffic and certificate expiry
  timed healthcheck  exit 0 if chronyd is synchronised (used by HEALTHCHECK)
  timed genkey       print a random value for TIME_SYNC_SECRET
  timed version      print version information

Configuration is done with TIME_* environment variables.
Documentation: https://github.com/xerobi/time
`

func main() {
	cmd := "run"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	switch cmd {
	case "run":
		os.Exit(app.Run())
	case "status":
		os.Exit(app.Status())
	case "healthcheck":
		os.Exit(app.HealthCheck())
	case "genkey":
		os.Exit(app.GenKey())
	case "version", "--version", "-v":
		fmt.Printf("xerobi/time %s (%s)\n%s\n", version.Version, version.Commit, app.ChronyVersion())
	case "help", "--help", "-h":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
}
