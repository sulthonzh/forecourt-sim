// SPDX-License-Identifier: Apache-2.0
//go:build integration

// The container half of the odoo integration proof: without
// FORECOURT_SIM_ODOO_URL the test starts its own postgres and Odoo
// Community 20 containers on the docker engine the test itself runs
// against, waits for the XML-RPC endpoint, and tears everything down.
// The engine is reached through the Docker Engine HTTP API over the
// unix socket, so no docker CLI and no third party dependency is
// needed. The containers are detached (the API equivalent of
// docker run -d --rm) with automatic removal, and the odoo port is
// published on the host loopback only.
package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	// odooSockEnv overrides the docker unix socket path.
	odooSockEnv = "FORECOURT_SIM_ODOO_DOCKER_SOCK"
	// odooSelfEnv overrides the test container id, for runners where
	// the hostname is not the container id.
	odooSelfEnv = "FORECOURT_SIM_ODOO_SELF_ID"
	// odooLabel marks every container and network this harness creates,
	// so a crashed run is swept by the next one.
	odooLabel = "forecourt-sim-odoo-itest"
	// odooEarlyFatalEnv marks the child probe run of the bootstrap
	// failure proof (see TestOdooBootstrapFailureLeavesNothing).
	odooEarlyFatalEnv = "FORECOURT_SIM_ODOO_EARLY_FATAL"
	odooImageRef      = "odoo:20"
	odooPostgresRef   = "postgres:16"
	odooPgUser        = "odoo"
	odooPgPassword    = "odoo"
	// odooReadyLimit bounds the first boot: the odoo image initialises
	// the base and sale modules before it serves.
	odooReadyLimit = 8 * time.Minute
	odooPollEvery  = 3 * time.Second
)

// dockerHost is a tiny client for the Docker Engine HTTP API over the
// unix socket.
type dockerHost struct{ hc *http.Client }

func newDockerHost(t *testing.T) *dockerHost {
	t.Helper()
	sock := os.Getenv(odooSockEnv)
	if sock == "" {
		sock = "/var/run/docker.sock"
	}
	if _, err := os.Stat(sock); err != nil {
		t.Fatalf("docker socket %s is missing (%v); run the test in a container "+
			"with the engine socket mounted or set %s", sock, err, odooSockEnv)
	}
	tr := &http.Transport{}
	tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
		var dl net.Dialer
		return dl.DialContext(ctx, "unix", sock)
	}
	return &dockerHost{hc: &http.Client{Transport: tr}}
}

// try performs one API call and never fails the test.
func (d *dockerHost) try(method, path string, in any) (int, []byte, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, "http://docker"+path, body)
	if err != nil {
		return 0, nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	resp, err := d.hc.Do(req.WithContext(ctx))
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	return resp.StatusCode, raw, nil
}

// api performs one API call and fails the test on transport errors.
func (d *dockerHost) api(t *testing.T, method, path string, in any) (int, []byte) {
	t.Helper()
	status, raw, err := d.try(method, path, in)
	if err != nil {
		t.Fatalf("docker %s %s: %v", method, path, err)
	}
	return status, raw
}

// pull makes sure the engine has the image, reading the whole pull
// stream (it ends when the pull ends).
func (d *dockerHost) pull(t *testing.T, image string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://docker/images/create?fromImage="+url.QueryEscape(image), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		t.Fatalf("pull %s: %v", image, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("pull %s: http %d: %.300s", image, resp.StatusCode, raw)
	}
	// a failed pull still answers HTTP 200: the failure is an error
	// object inside the event stream, and the drain must surface it
	// instead of logging a broken pull as a present image
	if err := drainPull(image, resp.Body); err != nil {
		t.Fatalf("pull %s: %v", image, err)
	}
	t.Logf("odoo itest: image %s present", image)
}

// sweepStale removes containers and networks a crashed earlier run
// left behind, so the test is idempotent across invocations.
func (d *dockerHost) sweepStale(t *testing.T) {
	t.Helper()
	filter := url.QueryEscape(fmt.Sprintf(`{"label":["%s=1"]}`, odooLabel))
	_, raw := d.api(t, "GET", "/containers/json?all=true&filters="+filter, nil)
	var cs []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
	}
	if err := json.Unmarshal(raw, &cs); err != nil {
		t.Fatalf("list odoo itest containers: %v", err)
	}
	for _, c := range cs {
		t.Logf("odoo itest: removing stale container %v", c.Names)
		_, _, _ = d.try(http.MethodPost, "/containers/"+c.ID+"/kill", nil)
		_, _, _ = d.try(http.MethodDelete, "/containers/"+c.ID+"?force=true&v=true", nil)
	}
	_, raw = d.api(t, "GET", "/networks?filters="+filter, nil)
	var ns []struct {
		ID   string `json:"Id"`
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(raw, &ns); err != nil {
		t.Fatalf("list odoo itest networks: %v", err)
	}
	for _, n := range ns {
		// a crashed run can leave an endpoint whose container is long
		// gone: the daemon keeps the entry and blocks the delete.
		// Force every remaining endpoint off by name before the
		// delete retries (the labelled network belongs to this
		// harness, so anything attached to it is a leftover too).
		_, nraw := d.api(t, "GET", "/networks/"+n.ID, nil)
		var net struct {
			Containers map[string]struct {
				Name string `json:"Name"`
			} `json:"Containers"`
		}
		if err := json.Unmarshal(nraw, &net); err == nil {
			for _, c := range net.Containers {
				_, _, _ = d.try(http.MethodPost, "/networks/"+n.ID+"/disconnect",
					map[string]any{"Container": c.Name, "Force": true})
			}
		}
		for i := 0; i < 5; i++ {
			status, _, err := d.try(http.MethodDelete, "/networks/"+n.ID, nil)
			if (err == nil && status == 204) || status == 404 {
				break
			}
			time.Sleep(time.Second)
		}
	}
}

// locateSelf reports whether the test itself runs in a container the
// engine knows, and returns its container id. Sibling containers then
// reach odoo through a shared network instead of a published port.
func (d *dockerHost) locateSelf(t *testing.T) (bool, string) {
	t.Helper()
	if id := os.Getenv(odooSelfEnv); id != "" {
		return true, id
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		if status, _, _ := d.try(http.MethodGet, "/containers/"+h+"/json", nil); status == 200 {
			return true, h
		}
	}
	// cgroup fallback: the daemon writes the container id into the
	// cgroup path of every process inside the container
	if data, err := os.ReadFile("/proc/self/cgroup"); err == nil {
		if id := cgroupContainerID(string(data)); id != "" {
			if status, _, _ := d.try(http.MethodGet, "/containers/"+id+"/json", nil); status == 200 {
				return true, id
			}
		}
	}
	return false, ""
}

func cgroupContainerID(data string) string {
	for _, line := range strings.Split(data, "\n") {
		for _, seg := range strings.Split(line, "/") {
			seg = strings.TrimSuffix(seg, ".scope")
			seg = strings.TrimPrefix(seg, "docker-")
			if len(seg) == 64 && isHex(seg) {
				return seg
			}
		}
	}
	return ""
}

func isHex(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return true
}

// run pulls and starts one detached container with automatic removal.
func (d *dockerHost) run(t *testing.T, name, image string, cfg map[string]any) string {
	t.Helper()
	cfg["Image"] = image
	d.pull(t, image)
	status, raw := d.api(t, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), cfg)
	if status != http.StatusCreated {
		t.Fatalf("create %s: http %d: %.300s", name, status, raw)
	}
	var created struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(raw, &created); err != nil || created.ID == "" {
		t.Fatalf("create %s: bad response %.300s", name, raw)
	}
	// a created container that never starts still exists on the engine;
	// register its removal before start so a start failure cannot leak it
	t.Cleanup(func() { _, _, _ = d.try(http.MethodDelete, "/containers/"+created.ID+"?force=1&v=1", nil) })
	status, raw = d.api(t, http.MethodPost, "/containers/"+created.ID+"/start", nil)
	if status != http.StatusNoContent {
		t.Fatalf("start %s: http %d: %.300s", name, status, raw)
	}
	return created.ID
}

func (d *dockerHost) inspect(t *testing.T, id string) map[string]any {
	t.Helper()
	status, raw := d.api(t, http.MethodGet, "/containers/"+id+"/json", nil)
	if status != http.StatusOK {
		t.Fatalf("inspect %s: http %d: %.300s", id, status, raw)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("inspect %s: %v", id, err)
	}
	return m
}

// containerIP returns the address of one container on one network.
func (d *dockerHost) containerIP(t *testing.T, id, netName string) string {
	t.Helper()
	m := d.inspect(t, id)
	ns, ok := m["NetworkSettings"].(map[string]any)
	if !ok {
		t.Fatalf("inspect %s: no NetworkSettings", id)
	}
	nets, ok := ns["Networks"].(map[string]any)
	if !ok {
		t.Fatalf("inspect %s: no Networks", id)
	}
	n, ok := nets[netName].(map[string]any)
	if !ok {
		t.Fatalf("container %s is not on network %s", id, netName)
	}
	ip, _ := n["IPAddress"].(string)
	if ip == "" {
		t.Fatalf("container %s has no address on %s", id, netName)
	}
	return ip
}

// publishedPort returns the loopback port the engine assigned to the
// container's 8069 binding.
func (d *dockerHost) publishedPort(t *testing.T, id string) string {
	t.Helper()
	m := d.inspect(t, id)
	ns, _ := m["NetworkSettings"].(map[string]any)
	ports, _ := ns["Ports"].(map[string]any)
	bindings, _ := ports["8069/tcp"].([]any)
	if len(bindings) == 0 {
		t.Fatalf("container %s publishes no loopback port for 8069", id)
	}
	b0, _ := bindings[0].(map[string]any)
	port, _ := b0["HostPort"].(string)
	if port == "" {
		t.Fatalf("container %s has an empty assigned port for 8069", id)
	}
	return port
}

// bootOdooContainers starts postgres and odoo on the engine and
// returns the odoo base URL once the server answers XML-RPC. The
// bootstrap registers its own teardown.
func bootOdooContainers(t *testing.T) string {
	t.Helper()
	return bootOdoo(t, odooPostgresRef, odooImageRef)
}

// bootOdoo is the bootstrap proper; the image references are
// parameters so the failure path can be exercised deterministically.
// The teardown is registered before anything but the network exists,
// with mutable container ids: an early failure (a pull, a create, a
// start, a port wait) tears down whatever exists instead of leaking
// labelled resources on the engine.
func bootOdoo(t *testing.T, pgImage, odooImage string) string {
	t.Helper()
	d := newDockerHost(t)
	d.sweepStale(t)

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	netName := "fsim-odoo-" + suffix
	netID := d.createNetwork(t, netName)

	inContainer, selfID := d.locateSelf(t)
	self := ""
	if inContainer {
		self = selfID
	}
	var pgID, odooID string
	t.Cleanup(func() { d.teardown(self, odooID, pgID, netID) })

	if inContainer {
		if _, _, err := d.try(http.MethodPost, "/networks/"+netID+"/connect",
			map[string]any{"Container": selfID}); err != nil {
			t.Fatalf("connect the test container to %s: %v", netName, err)
		}
	}

	labels := map[string]string{odooLabel: "1"}
	pgName := "fsim-odoo-db-" + suffix
	pgID = d.run(t, pgName, pgImage, map[string]any{
		"Env": []string{
			// the env replaces the image defaults, so the image PATH
			// comes along (the entrypoint needs it for initdb and friends)
			"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin" +
				":/usr/lib/postgresql/16/bin",
			"POSTGRES_USER=" + odooPgUser,
			"POSTGRES_PASSWORD=" + odooPgPassword,
			"POSTGRES_DB=postgres",
		},
		// the create API does not inherit the image command the way
		// docker run does: pin the official entrypoint and command
		"Entrypoint": []string{"/usr/local/bin/docker-entrypoint.sh"},
		"Cmd":        []string{"postgres"},
		"Labels":     labels,
		"HostConfig": map[string]any{"AutoRemove": true, "NetworkMode": netName},
	})
	pgIP := d.containerIP(t, pgID, netName)
	d.waitPort(t, pgIP, "5432", time.Minute)

	odooName := "fsim-odoo-app-" + suffix
	odooID = d.run(t, odooName, odooImage, map[string]any{
		"Env": []string{
			// the env replaces the image defaults, so the standard PATH
			// comes along (the entrypoint runs odoo and wait-for-psql.py
			// from it)
			"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
			"HOST=" + pgName,
			"PORT=5432",
			"USER=" + odooPgUser,
			"PASSWORD=" + odooPgPassword,
		},
		"Cmd": []string{"odoo", "-d", odooDBName, "-i", "base,sale", "--without-demo=all"},
		// same as above: the official image entrypoint is pinned
		"Entrypoint": []string{"/entrypoint.sh"},
		"Labels":     labels,
		"HostConfig": map[string]any{
			"AutoRemove":  true,
			"NetworkMode": netName,
			"PortBindings": map[string]any{
				"8069/tcp": []any{map[string]any{"HostIp": "127.0.0.1", "HostPort": ""}},
			},
		},
	})

	var base string
	if inContainer {
		base = "http://" + net.JoinHostPort(d.containerIP(t, odooID, netName), "8069")
	} else {
		base = "http://" + net.JoinHostPort("127.0.0.1", d.publishedPort(t, odooID))
	}

	t.Logf("odoo itest: waiting for %s to initialise the %s database "+
		"(base and sale modules, this takes minutes): %s", odooImage, odooDBName, base)
	d.waitOdoo(t, base)
	return base
}

// listLabelled returns the names of the containers and the networks
// the odoo itest label marks on the engine.
func (d *dockerHost) listLabelled(t *testing.T) ([]string, []string) {
	t.Helper()
	filter := url.QueryEscape(fmt.Sprintf(`{"label":["%s=1"]}`, odooLabel))
	_, raw := d.api(t, "GET", "/containers/json?all=true&filters="+filter, nil)
	var cs []struct {
		ID    string   `json:"Id"`
		Names []string `json:"Names"`
	}
	if err := json.Unmarshal(raw, &cs); err != nil {
		t.Fatalf("list odoo itest containers: %v", err)
	}
	containerNames := make([]string, 0, len(cs))
	for _, c := range cs {
		containerNames = append(containerNames, strings.Join(c.Names, ","))
	}
	_, raw = d.api(t, "GET", "/networks?filters="+filter, nil)
	var ns []struct {
		Name string `json:"Name"`
	}
	if err := json.Unmarshal(raw, &ns); err != nil {
		t.Fatalf("list odoo itest networks: %v", err)
	}
	netNames := make([]string, 0, len(ns))
	for _, n := range ns {
		netNames = append(netNames, n.Name)
	}
	return containerNames, netNames
}

// TestOdooBootstrapFailureLeavesNothing pins the teardown contract of
// the bootstrap: an early failure (a postgres reference the engine
// refuses to parse, so the pull dies before any container exists)
// must tear down whatever exists and leave nothing labelled
// forecourt-sim-odoo-itest on the engine. The failing bootstrap runs
// in a child test binary (a bootstrap failure is a t.Fatal there);
// this parent then inspects the engine.
func TestOdooBootstrapFailureLeavesNothing(t *testing.T) {
	if os.Getenv(odooGateEnv) != "1" {
		t.Skipf("set %s=1 to run the odoo integration proofs", odooGateEnv)
	}
	d := newDockerHost(t)
	d.sweepStale(t)

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=TestOdooBootstrapEarlyFatal", "-test.count=1")
	cmd.Env = append(os.Environ(), odooGateEnv+"=1", odooEarlyFatalEnv+"=1")
	out, err := cmd.CombinedOutput()
	t.Logf("early-fatal probe exit %v (a bootstrap failure is expected): %.500s", err, out)
	if err == nil {
		t.Fatal("the early-fatal probe must fail; it exited zero")
	}
	if !strings.Contains(string(out), "NotAValidReference") {
		t.Fatalf("the early-fatal probe must fail on the invalid image reference; got: %.500s", out)
	}

	cs, ns := d.listLabelled(t)
	if len(cs) != 0 || len(ns) != 0 {
		t.Fatalf("the failed bootstrap left %d containers and %d networks labelled %s on the engine: %v / %v",
			len(cs), len(ns), odooLabel, cs, ns)
	}
}

// TestOdooBootstrapEarlyFatal is the child target of the bootstrap
// failure proof; it only acts under the probe marker.
func TestOdooBootstrapEarlyFatal(t *testing.T) {
	if os.Getenv(odooEarlyFatalEnv) != "1" || os.Getenv(odooGateEnv) != "1" {
		t.Skip("probe mode only (set FORECOURT_SIM_ODOO_EARLY_FATAL=1)")
	}
	bootOdoo(t, "NotAValidReference", odooImageRef)
}

func (d *dockerHost) createNetwork(t *testing.T, netName string) string {
	t.Helper()
	status, raw := d.api(t, http.MethodPost, "/networks/create", map[string]any{
		"Name":   netName,
		"Labels": map[string]string{odooLabel: "1"},
	})
	if status != http.StatusCreated {
		t.Fatalf("create network %s: http %d: %.300s", netName, status, raw)
	}
	var out struct {
		ID string `json:"Id"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.ID == "" {
		t.Fatalf("create network %s: bad response %.300s", netName, raw)
	}
	return out.ID
}

// waitPort blocks until a TCP endpoint accepts, or the limit passes.
func (d *dockerHost) waitPort(t *testing.T, host, port string, limit time.Duration) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), 2*time.Second)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s:%s never accepted a connection: %v", host, port, err)
		}
		time.Sleep(time.Second)
	}
}

// waitOdoo polls the XML-RPC version method until the server answers
// or the readiness limit passes.
func (d *dockerHost) waitOdoo(t *testing.T, base string) {
	t.Helper()
	probe := &odooClient{
		commonURL: strings.TrimRight(base, "/") + "/xmlrpc/2/common",
		hc:        &http.Client{Timeout: 30 * time.Second},
	}
	deadline := time.Now().Add(odooReadyLimit)
	for {
		v, err := probe.call(probe.commonURL, "version")
		if err == nil {
			if vs, ok := v.(map[string]any); ok {
				t.Logf("odoo itest: server version %v is up", vs["server_version"])
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("odoo did not answer xmlrpc at %s within %v: %v", base, odooReadyLimit, err)
		}
		time.Sleep(odooPollEvery)
	}
}

// teardown disconnects the test container from the network, kills the
// containers (automatic removal reaps them) and deletes the network
// once its endpoints are gone. Removal and the network detach are
// asynchronous on the daemon, so the delete is retried patiently;
// whatever survives is swept by the next run.
func (d *dockerHost) teardown(self, odooID, pgID, netID string) {
	if self != "" {
		// the test container itself is an endpoint of the network and
		// would keep the delete blocked until after the process exits
		_, _, _ = d.try(http.MethodPost, "/networks/"+netID+"/disconnect",
			map[string]any{"Container": self, "Force": true})
	}
	_, _, _ = d.try(http.MethodPost, "/containers/"+odooID+"/kill", nil)
	_, _, _ = d.try(http.MethodPost, "/containers/"+pgID+"/kill", nil)
	for i := 0; i < 30; i++ {
		status, raw, err := d.try(http.MethodDelete, "/networks/"+netID, nil)
		if (err == nil && status == 204) || status == 404 {
			return
		}
		if i == 0 {
			fmt.Printf("odoo itest: teardown network retry %d: status %d: %.200s\n",
				i, status, raw)
		}
		time.Sleep(2 * time.Second)
	}
}
