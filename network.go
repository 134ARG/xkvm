package kvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

const publicIPLookupTimeout = 5 * time.Second

type RpcPublicIP struct {
	Family      string     `json:"family"`
	IPAddress   string     `json:"ip,omitempty"`
	LastUpdated *time.Time `json:"last_updated,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// Network configuration and .local discovery belong to Linux. Read a new
// snapshot only while a client has the network settings page open.
type networkSnapshot struct {
	InterfaceName string        `json:"interface_name"`
	Hostname      string        `json:"hostname"`
	MACAddress    string        `json:"mac_address"`
	Up            bool          `json:"up"`
	Online        bool          `json:"online"`
	IPv4Address   string        `json:"ipv4_address,omitempty"`
	IPv4Addresses []string      `json:"ipv4_addresses,omitempty"`
	IPv6LinkLocal string        `json:"ipv6_link_local,omitempty"`
	IPv6Gateway   string        `json:"ipv6_gateway,omitempty"`
	IPv6Addresses []ipv6Address `json:"ipv6_addresses,omitempty"`
	Netmask       string        `json:"netmask,omitempty"`
	Gateway       string        `json:"gateway,omitempty"`
	DNS           []string      `json:"dns_servers,omitempty"`
	ServerID      string        `json:"server_id,omitempty"`
	LeaseExpiry   *time.Time    `json:"lease_expiry,omitempty"`
}

type ipv6Address struct {
	Address           string `json:"address"`
	Prefix            string `json:"prefix"`
	ValidLifetime     *int   `json:"valid_lifetime,omitempty"`
	PreferredLifetime *int   `json:"preferred_lifetime,omitempty"`
	Deprecated        bool   `json:"flag_deprecated,omitempty"`
	DADFailed         bool   `json:"flag_dad_failed,omitempty"`
}

func lifetime(seconds int) *int {
	if seconds < 0 || seconds == 0xffffffff {
		return nil
	}
	return &seconds
}

func rpcGetNetworkState() (*networkSnapshot, error) {
	const iface = "wlan0"
	link, err := netlink.LinkByName(iface)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", iface, err)
	}
	addrs, err := netlink.AddrList(link, netlink.FAMILY_ALL)
	if err != nil {
		return nil, err
	}
	hostname, _ := os.Hostname()
	hostname, _, _ = strings.Cut(hostname, ".")
	state := &networkSnapshot{
		InterfaceName: iface,
		Hostname:      hostname,
		MACAddress:    link.Attrs().HardwareAddr.String(),
		Up:            link.Attrs().OperState == netlink.OperUp,
	}
	for _, a := range addrs {
		switch {
		case a.IP.To4() != nil:
			if state.IPv4Address == "" {
				state.IPv4Address = a.IP.String()
				state.Netmask = net.IP(a.Mask).String()
			} else if len(state.IPv4Addresses) < 4 {
				state.IPv4Addresses = append(state.IPv4Addresses, a.IPNet.String())
			}
		case a.IP.IsLinkLocalUnicast():
			state.IPv6LinkLocal = a.IP.String()
		case a.IP.IsGlobalUnicast() && len(state.IPv6Addresses) < 4:
			state.IPv6Addresses = append(state.IPv6Addresses, ipv6Address{
				Address: a.IP.String(), Prefix: (&net.IPNet{IP: a.IP.Mask(a.Mask), Mask: a.Mask}).String(),
				ValidLifetime: lifetime(a.ValidLft), PreferredLifetime: lifetime(a.PreferedLft),
				Deprecated: a.Flags&unix.IFA_F_DEPRECATED != 0, DADFailed: a.Flags&unix.IFA_F_DADFAILED != 0,
			})
		}
		if state.Up && a.IP.IsGlobalUnicast() {
			state.Online = true
		}
	}
	if state.Up {
		state.readNetworkManager()
	}
	// Keep the response small enough for a single SCTP DATA chunk in Firefox.
	for data, _ := json.Marshal(state); len(data) > 1024; data, _ = json.Marshal(state) {
		switch {
		case len(state.IPv6Addresses) > 1:
			state.IPv6Addresses = state.IPv6Addresses[:len(state.IPv6Addresses)-1]
		case len(state.IPv4Addresses) > 0:
			state.IPv4Addresses = state.IPv4Addresses[:len(state.IPv4Addresses)-1]
		case len(state.DNS) > 0:
			state.DNS = state.DNS[:len(state.DNS)-1]
		default:
			return state, nil
		}
	}
	return state, nil
}

// nmcli is optional: a missing or busy daemon must not hide kernel addresses.
func (s *networkSnapshot) readNetworkManager() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nmcli", "-t", "-e", "no", "-f", "IP4.GATEWAY,IP4.DNS,IP6.GATEWAY,DHCP4.OPTION", "device", "show", s.InterfaceName)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return
	}
	for line := range strings.Lines(string(out)) {
		field, value, _ := strings.Cut(strings.TrimSpace(line), ":")
		key, _, _ := strings.Cut(field, "[")
		switch key {
		case "IP4.GATEWAY":
			s.Gateway = value
		case "IP6.GATEWAY":
			s.IPv6Gateway = value
		case "IP4.DNS":
			if value != "" && len(s.DNS) < 4 {
				s.DNS = append(s.DNS, value)
			}
		case "DHCP4.OPTION":
			option, v, _ := strings.Cut(value, "=")
			v = strings.TrimSpace(v)
			switch strings.TrimSpace(option) {
			case "dhcp_server_identifier":
				s.ServerID = v
			case "expiry":
				if sec, err := strconv.ParseInt(v, 10, 64); err == nil && sec > 0 {
					expiry := time.Unix(sec, 0).UTC()
					s.LeaseExpiry = &expiry
				}
			}
		}
	}
}

func rpcGetPublicIPAddresses() ([]RpcPublicIP, error) {
	config := currentConfig()
	now := time.Now()

	return []RpcPublicIP{
		queryPublicIPRow("ipv4", config.Web.PublicIPv4Endpoint, "tcp4", true, now),
		queryPublicIPRow("ipv6", config.Web.PublicIPv6Endpoint, "tcp6", false, now),
	}, nil
}

func queryPublicIPRow(family, endpoint, network string, ipv4 bool, now time.Time) RpcPublicIP {
	result := RpcPublicIP{Family: family}

	ip, code, err := queryPublicIP(endpoint, network, ipv4)
	if err == nil {
		networkLogger.Debug().Str("family", family).Str("ip", ip.String()).Msg("public IP query succeeded")
		result.IPAddress = ip.String()
		result.LastUpdated = &now
		return result
	}

	result.Error = code
	if strings.TrimSpace(endpoint) == "" {
		networkLogger.Debug().Str("family", family).Str("error", code).Msg("public IP endpoint is not configured")
	} else {
		networkLogger.Warn().Err(err).Str("family", family).Str("endpoint", endpoint).Str("error", code).Msg("public IP query failed")
	}
	return result
}

func queryPublicIP(endpoint, network string, ipv4 bool) (net.IP, string, error) {
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		return nil, "not configured", fmt.Errorf("public IP endpoint is not configured")
	}
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "http://" + endpoint
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, _, addr string) (net.Conn, error) {
		return (&net.Dialer{Timeout: publicIPLookupTimeout}).DialContext(ctx, network, addr)
	}

	client := &http.Client{
		Transport: transport,
		Timeout:   publicIPLookupTimeout,
	}

	resp, err := client.Get(endpoint)
	if err != nil {
		return nil, publicIPRequestErrorCode(err), err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, strconv.Itoa(resp.StatusCode), fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 128))
	if err != nil {
		return nil, "read failed", err
	}

	ip := net.ParseIP(strings.TrimSpace(string(body)))
	if ip == nil {
		return nil, "parse failed", fmt.Errorf("invalid IP address")
	}
	if ipv4 {
		ip = ip.To4()
		if ip == nil {
			return nil, "wrong family", fmt.Errorf("expected IPv4 address")
		}
		return ip, "", nil
	}
	if ip.To4() != nil {
		return nil, "wrong family", fmt.Errorf("expected IPv6 address")
	}
	return ip, "", nil
}

func publicIPRequestErrorCode(err error) string {
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "timeout"
	}
	return "request failed"
}
