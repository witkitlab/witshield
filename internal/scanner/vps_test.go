package scanner

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/witkitlab/witshield/internal/domain"
)

func listenRow(address string, port int) string {
	return fmt.Sprintf("0: %s:%04X 00000000:0000 0A\n", address, port)
}

func tcpData(rows ...string) []byte {
	return []byte("sl local_address rem_address st\n" + strings.Join(rows, ""))
}

func TestDataServicePortCheck(t *testing.T) {
	const v4All = "00000000"
	const v6All = "00000000000000000000000000000000"
	host := fakeHost{files: map[string][]byte{
		"/proc/net/tcp":  tcpData(listenRow(v4All, 2375), listenRow("0A00000A", 6379), listenRow(v4All, 3306), listenRow(v4All, 5432)),
		"/proc/net/tcp6": tcpData(listenRow(v6All, 6379), listenRow(v6All, 9200), listenRow(v6All, 11211), listenRow(v6All, 27017)),
	}}
	items, err := checkDataServicePorts(context.Background(), host)
	want := []string{"Docker API TCP 2375", "MySQL TCP 3306", "PostgreSQL TCP 5432", "Redis TCP 6379", "Elasticsearch TCP 9200", "Memcached TCP 11211", "MongoDB TCP 27017"}
	if err != nil || len(items) != len(want) {
		t.Fatalf("findings=%#v err=%v", items, err)
	}
	for i, evidence := range want {
		severity := domain.SeverityHigh
		if i == 0 {
			severity = domain.SeverityCritical
		}
		if items[i].Evidence != evidence || items[i].Severity != severity {
			t.Errorf("finding %d: %#v", i, items[i])
		}
	}
}

func TestVPSPortChecksIgnoreLoopbackAndNonListeners(t *testing.T) {
	host := fakeHost{files: map[string][]byte{
		"/proc/net/tcp": tcpData(listenRow("0200007F", 6379), "0: 00000000:0947 00000000:0000 01\n"),
		"/proc/net/tcp6": tcpData(
			listenRow("00000000000000000000000001000000", 8888),
			listenRow("0000000000000000FFFF00000100007F", 3306),
		),
	}}
	for _, check := range []Check{
		CheckFunc{"data", checkDataServicePorts}, CheckFunc{"panels", checkPanelPorts},
	} {
		findings, err := check.Run(context.Background(), host)
		if err != nil || len(findings) != 0 {
			t.Errorf("%s findings=%#v err=%v", check.Name(), findings, err)
		}
	}
}

func TestDataServicePortsPartialCoverage(t *testing.T) {
	host := fakeHost{files: map[string][]byte{
		"/proc/net/tcp":  tcpData(listenRow("00000000", 6379)),
		"/proc/net/tcp6": tcpData(listenRow("malformed_address", 3306)),
	}}
	selection := CheckFunc{"data_service_listeners", checkDataServicePorts}
	scanner := NewWithHost(host, false, selection)
	report, err := scanner.Scan(context.Background(), "local")
	if err != nil || len(report.Findings) != 1 || !strings.Contains(string(report.Summary), `"completedChecks":0`) || !strings.Contains(string(report.Summary), "/proc/net/tcp6") {
		t.Fatalf("summary=%s findings=%#v err=%v", report.Summary, report.Findings, err)
	}
	if findings, err := checkDataServicePorts(context.Background(), fakeHost{}); err == nil || len(findings) != 0 {
		t.Fatalf("missing tables should be incomplete: findings=%#v err=%v", findings, err)
	}
}

type deniedVPSHost struct {
	fakeHost
	denied string
}

func (host deniedVPSHost) ReadFile(path string) ([]byte, error) {
	if path == host.denied {
		return nil, fs.ErrPermission
	}
	return host.fakeHost.ReadFile(path)
}

func TestManagementPanelPorts(t *testing.T) {
	host := fakeHost{files: map[string][]byte{
		"/proc/net/tcp":   tcpData(listenRow("00000000", 8888), listenRow("00000000", 49152)),
		onePanelCtlConfig: []byte("ORIGINAL_PASSWORD=fixture-secret\nORIGINAL_PORT=\"49152\"\n"),
	}}
	findings, err := checkPanelPorts(context.Background(), host)
	if err == nil || !strings.Contains(err.Error(), "TCP 49152 仅匹配安装时记录的端口") || len(findings) != 1 || findings[0].Evidence != "BaoTa TCP 8888" || findings[0].Severity != domain.SeverityMedium {
		t.Fatalf("findings=%#v err=%v", findings, err)
	}
	findings, err = checkPanelPorts(context.Background(), deniedVPSHost{host, onePanelCtlConfig})
	if err == nil || len(findings) != 1 || findings[0].Evidence != "BaoTa TCP 8888" {
		t.Fatalf("partial panel data must preserve BaoTa evidence: findings=%#v err=%v", findings, err)
	}
	host.files[onePanelCtlConfig] = []byte("ORIGINAL_PORT=66000\n")
	findings, err = checkPanelPorts(context.Background(), host)
	if err == nil || len(findings) != 1 {
		t.Fatalf("invalid panel setting must be incomplete: findings=%#v err=%v", findings, err)
	}
	delete(host.files, onePanelCtlConfig)
	findings, err = checkPanelPorts(context.Background(), host)
	if err != nil || len(findings) != 1 {
		t.Fatalf("absent installation should be skipped: findings=%#v err=%v", findings, err)
	}
}

func TestPanelPortChangeLeavesCoverageIncomplete(t *testing.T) {
	for _, oldPortActive := range []bool{false, true} {
		rows := []string{listenRow("00000000", 49200)}
		if oldPortActive {
			rows = append(rows, listenRow("00000000", 49152))
		}
		host := fakeHost{files: map[string][]byte{
			"/proc/net/tcp":   tcpData(rows...),
			onePanelCtlConfig: []byte("ORIGINAL_PASSWORD=fixture-secret\nORIGINAL_PORT=49152\n"),
		}}
		check := CheckFunc{"panel_listeners", checkPanelPorts}
		report, err := NewWithHost(host, false, check).Scan(context.Background(), "local")
		if err != nil || len(report.Findings) != 0 {
			t.Fatalf("oldPortActive=%t findings=%#v err=%v", oldPortActive, report.Findings, err)
		}
		summary := string(report.Summary)
		if !strings.Contains(summary, `"completedChecks":0`) || !strings.Contains(summary, "1Panel 当前端口未核实") ||
			strings.Contains(summary, "TCP 49152") != oldPortActive || strings.Contains(summary, "49200") || strings.Contains(summary, "fixture-secret") {
			t.Fatalf("oldPortActive=%t summary=%s", oldPortActive, summary)
		}
	}
}

func TestAutomaticSecurityUpdates(t *testing.T) {
	const program = "/usr/bin/unattended-upgrade"
	osRelease := map[string][]byte{"/etc/os-release": []byte("ID=linuxmint\nID_LIKE=\"ubuntu debian\"\n")}
	for _, tc := range []struct {
		name    string
		host    Host
		finding bool
		missing bool
	}{
		{"package absent", fakeHost{files: osRelease}, true, false},
		{"enabled", fakeHost{files: osRelease, modes: map[string]fs.FileMode{program: 0o755}, probes: map[Probe][]byte{ProbeAutoUpdates: []byte("AutoUpgrade='1'\nEnabled='1'\n")}}, false, false},
		{"globally disabled", fakeHost{files: osRelease, modes: map[string]fs.FileMode{program: 0o755}, probes: map[Probe][]byte{ProbeAutoUpdates: []byte("AutoUpgrade='1'\nEnabled='0'\n")}}, true, false},
		{"upgrade interval disabled", fakeHost{files: osRelease, modes: map[string]fs.FileMode{program: 0o755}, probes: map[Probe][]byte{ProbeAutoUpdates: []byte("AutoUpgrade='0'\n")}}, true, false},
		{"probe unavailable", fakeHost{files: osRelease, modes: map[string]fs.FileMode{program: 0o755}}, false, true},
		{"probe malformed", fakeHost{files: osRelease, modes: map[string]fs.FileMode{program: 0o755}, probes: map[Probe][]byte{ProbeAutoUpdates: []byte("W: unable to read configuration\nAutoUpgrade='1'\n")}}, false, true},
		{"os unavailable", fakeHost{}, false, true},
		{"other OS", fakeHost{files: map[string][]byte{"/etc/os-release": []byte("ID=fedora\n")}}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items, err := checkAutomaticSecurityUpdates(context.Background(), tc.host)
			if (err != nil) != tc.missing || (len(items) != 0) != tc.finding || (len(items) == 1 && items[0].Severity != domain.SeverityLow) {
				t.Fatalf("findings=%#v err=%v", items, err)
			}
		})
	}
}

func TestStandaloneVPSChecksKeepAgentProfile(t *testing.T) {
	names := map[string]bool{}
	for _, check := range Builtins() {
		names[check.Name()] = true
	}
	for _, check := range StandaloneChecks() {
		delete(names, check.Name())
	}
	if len(names) != 0 || len(StandaloneChecks()) != len(Builtins())+4 {
		t.Fatal("standalone checks must extend the existing profile by four checks")
	}
	findings, err := checkSuspectedMiners(context.Background(), SystemHost{Root: t.TempDir()})
	if len(findings) != 0 || err == nil || !strings.Contains(err.Error(), "root") {
		t.Fatalf("an observer cannot report a clean process check: findings=%#v err=%v", findings, err)
	}
}
