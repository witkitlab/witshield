package scanner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/witkitlab/witshield/internal/domain"
	"github.com/witkitlab/witshield/internal/observation"
)

// StandaloneChecks adds local VPS checks for the standalone CLI. The Agent and
// Helper continue using their existing observation and scan profiles.
func StandaloneChecks() []Check {
	return append(Builtins(),
		CheckFunc{"data_service_listeners", checkDataServicePorts},
		CheckFunc{"panel_listeners", checkPanelPorts},
		CheckFunc{"automatic_security_updates", checkAutomaticSecurityUpdates},
		CheckFunc{"suspected_miners", checkSuspectedMiners},
	)
}

type servicePort struct {
	port int
	name string
}

var dataServicePorts = []servicePort{
	{3306, "MySQL"},
	{5432, "PostgreSQL"},
	{6379, "Redis"},
	{9200, "Elasticsearch"},
	{11211, "Memcached"},
	{27017, "MongoDB"},
}

func checkDataServicePorts(_ context.Context, host Host) ([]domain.Finding, error) {
	ports, err := readNonLoopbackTCPPorts(host)
	var findings []domain.Finding
	if ports[2375] {
		findings = append(findings, finding(domain.SeverityCritical, "network", "Docker API listens on a non-loopback interface", "TCP port 2375 is commonly used by Docker without TLS; Docker API access is root-equivalent.", "Docker API TCP 2375", "Identify the listener and restrict Docker to a Unix socket or a trusted network with authenticated TLS. Check cloud security groups separately."))
	}
	for _, service := range dataServicePorts {
		if ports[service.port] {
			evidence := fmt.Sprintf("%s TCP %d", service.name, service.port)
			findings = append(findings, finding(domain.SeverityHigh, "network", "Data service listens on a non-loopback interface", "A TCP port commonly used by a data service is listening beyond localhost. Actual service identity and external reachability depend on the host and network.", evidence, "Identify the listener, restrict it to loopback or a trusted network, and review cloud security groups."))
		}
	}
	return findings, err
}

const onePanelCtlConfig = "/usr/local/bin/1pctl"
const panelConfigLimit = 256 << 10

func checkPanelPorts(_ context.Context, host Host) ([]domain.Finding, error) {
	ports, portErr := readNonLoopbackTCPPorts(host)
	var findings []domain.Finding
	if ports[8888] {
		findings = append(findings, finding(domain.SeverityMedium, "network", "Management panel port listens on a non-loopback interface", "The default BaoTa port is listening beyond localhost. Check which service owns it and whether the network permits outside access.", "BaoTa TCP 8888", "Confirm the service, enable the panel's secure entrance, and restrict the port to trusted source addresses in the firewall and cloud security group."))
	}
	port, configErr := onePanelInstalledPort(host)
	if port != 0 {
		// Port changes update 1Panel's settings database independently of
		// the original port in 1pctl. A matching listener is only a hint.
		configErr = errors.New("1Panel 当前端口未核实")
		if ports[port] {
			configErr = fmt.Errorf("1Panel 当前端口未核实，TCP %d 仅匹配安装时记录的端口", port)
		}
	}
	return findings, errors.Join(portErr, configErr)
}

func onePanelInstalledPort(host Host) (int, error) {
	var data []byte
	var err error
	if system, ok := host.(SystemHost); ok {
		data, err = system.readPanelConfig()
	} else {
		data, err = host.ReadFile(onePanelCtlConfig)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil || len(data) > panelConfigLimit {
		return 0, errors.New("1Panel 安装端口配置无法读取，当前端口未核实")
	}

	// 1Panel's installer stores its original port in a literal assignment
	// in its control script. Read only that setting and never source the script.
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		raw, ok := strings.CutPrefix(strings.TrimSpace(scanner.Text()), "ORIGINAL_PORT=")
		if !ok {
			continue
		}
		value, _, _ := strings.Cut(raw, "#")
		value = strings.TrimSpace(value)
		if len(value) > 1 && (value[0] == '\'' || value[0] == '"') && value[0] == value[len(value)-1] {
			value = value[1 : len(value)-1]
		}
		port, convErr := strconv.ParseUint(value, 10, 16)
		if convErr == nil && port != 0 {
			return int(port), nil
		}
		break
	}
	return 0, errors.New("1Panel 安装端口缺失或无效，当前端口未核实")
}

func (host SystemHost) readPanelConfig() ([]byte, error) {
	rootPath := host.Root
	if rootPath == "" {
		rootPath = "/"
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	file, err := root.OpenFile(strings.TrimPrefix(onePanelCtlConfig, "/"), os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("1Panel configuration is not a regular file")
	}
	return io.ReadAll(io.LimitReader(file, panelConfigLimit+1))
}

func checkAutomaticSecurityUpdates(ctx context.Context, host Host) ([]domain.Finding, error) {
	release, err := host.ReadFile("/etc/os-release")
	if errors.Is(err, fs.ErrNotExist) {
		release, err = host.ReadFile("/usr/lib/os-release")
	}
	if err != nil || !isDebian(release) {
		return nil, errors.New("automatic security updates could not be checked on this system")
	}
	if isObserverRoot(host) {
		return nil, errors.New("effective APT settings are unavailable in observer mode")
	}
	info, err := host.Stat("/usr/bin/unattended-upgrade")
	evidence := "unattended-upgrades is not installed"
	if !errors.Is(err, fs.ErrNotExist) {
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
			return nil, errors.New("unattended-upgrades installation could not be checked")
		}
		config, probeErr := host.Probe(ctx, ProbeAutoUpdates)
		if probeErr != nil {
			return nil, errors.New("effective automatic upgrade settings could not be read")
		}
		enabled, valid := aptAutomaticUpgradesEnabled(string(config))
		if !valid {
			return nil, errors.New("effective automatic upgrade settings could not be parsed")
		}
		if enabled {
			return nil, nil
		}
		evidence = "APT periodic unattended upgrades are disabled"
	}
	return []domain.Finding{finding(domain.SeverityLow, "updates", "Automatic security upgrades are disabled", "Debian-family systems can install critical security updates automatically between maintenance sessions.", evidence, "Install unattended-upgrades and review the distribution's policy before enabling it.")}, nil
}

func isDebian(data []byte) bool {
	for _, line := range strings.Split(string(data), "\n") {
		key, raw, _ := strings.Cut(strings.TrimSpace(line), "=")
		if key == "ID" || key == "ID_LIKE" {
			fields := strings.Fields(strings.Trim(raw, `"'`))
			if slices.Contains(fields, "debian") || slices.Contains(fields, "ubuntu") {
				return true
			}
		}
	}
	return false
}

func aptAutomaticUpgradesEnabled(settings string) (enabled, valid bool) {
	periodic, upgrades := true, false
	for _, line := range strings.Split(strings.TrimSpace(settings), "\n") {
		if line == "" {
			continue
		}
		name, quoted, ok := strings.Cut(line, "=")
		if !ok || len(quoted) < 2 || quoted[0] != '\'' || quoted[len(quoted)-1] != '\'' {
			return false, false
		}
		value := quoted[1 : len(quoted)-1]
		switch name {
		case "Enabled":
			if value != "0" && value != "1" {
				return false, false
			}
			periodic = value == "1"
		case "AutoUpgrade":
			if value == "always" {
				upgrades = true
				continue
			}
			days, err := strconv.ParseUint(value, 10, 32)
			if err != nil {
				return false, false
			}
			upgrades = days > 0
		default:
			return false, false
		}
	}
	return periodic && upgrades, true
}

func checkSuspectedMiners(ctx context.Context, host Host) ([]domain.Finding, error) {
	system, ok := host.(SystemHost)
	if !ok || system.ObserverRoot() || os.Geteuid() != 0 {
		return nil, errors.New("suspected miner check needs local root access to process metadata")
	}
	count, err := observation.SuspectedMiners(ctx, system.Root)
	if count == 0 {
		return nil, err
	}
	evidence := fmt.Sprintf("%d processes matched local miner indicators", count)
	return []domain.Finding{finding(domain.SeverityHigh, "process", "Suspected mining processes found", "Observed a known miner name or sustained high CPU from a temporary or deleted executable. These indicators do not confirm mining.", evidence, "Review processes locally, confirm whether they are expected, and investigate unfamiliar workloads without stopping services blindly.")}, err
}
