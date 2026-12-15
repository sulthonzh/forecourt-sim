// SPDX-License-Identifier: Apache-2.0
// Command healthprobe is the container image's HEALTHCHECK probe. The
// runtime stage is FROM scratch: no shell, no curl (README "Where to
// curl from" says exactly this), so the image ships this second tiny
// binary next to the station and the HEALTHCHECK execs it. It GETs
// the control plane's /healthz and exits 0 on HTTP 200, 1 on anything
// else (the Docker HEALTHCHECK contract: 0 healthy, 1 unhealthy). The
// default URL is the image's own control-addr default; a station
// started with a different --control-addr must override the
// HEALTHCHECK command too.
package main

import (
	"fmt"
	"net/http"
	"os"
	"time"
)

func main() {
	url := "http://127.0.0.1:17100/healthz"
	if len(os.Args) > 1 {
		url = os.Args[1]
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, "healthprobe:", err)
		os.Exit(1)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(os.Stderr, "healthprobe: %s answered HTTP %d\n", url, resp.StatusCode)
		os.Exit(1)
	}
}
