package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

type listenConfig struct {
	HTTPAddr   string
	UDPNetwork string
	UDPAddr    string
}

type minimalConfigFile struct {
	System struct {
		Host string `yaml:"Host"`
		Port string `yaml:"Port"`
	} `yaml:"System"`
	Web struct {
		Port string `yaml:"Port"`
	} `yaml:"Web"`
}

func loadListenConfig(configPath, httpOverride, udpOverride string) (listenConfig, error) {
	cfg := listenConfig{
		HTTPAddr:   ":9000",
		UDPNetwork: "udp",
		UDPAddr:    ":60050",
	}
	if strings.TrimSpace(configPath) != "" {
		raw, err := os.ReadFile(configPath) // #nosec G304 -- Operator explicitly selects config path via -c.
		if err != nil {
			return listenConfig{}, fmt.Errorf("read config %q: %w", configPath, err)
		}
		var parsed minimalConfigFile
		if err := yaml.Unmarshal(raw, &parsed); err != nil {
			return listenConfig{}, fmt.Errorf("parse config %q: %w", configPath, err)
		}
		webPort := strings.TrimSpace(parsed.Web.Port)
		if webPort == "" {
			webPort = "9000"
		}
		cfg.HTTPAddr = ":" + webPort

		udpPort := 60050
		if rawPort := strings.TrimSpace(parsed.System.Port); rawPort != "" {
			parsedPort, err := strconv.Atoi(rawPort)
			if err != nil || parsedPort <= 0 || parsedPort > 65535 {
				return listenConfig{}, fmt.Errorf("invalid System.Port %q", rawPort)
			}
			udpPort = parsedPort
		}
		host := strings.TrimSpace(parsed.System.Host)
		if ip := net.ParseIP(host); ip != nil {
			if ip.To4() != nil {
				cfg.UDPNetwork = "udp4"
			} else {
				cfg.UDPNetwork = "udp6"
			}
		}
		cfg.UDPAddr = net.JoinHostPort(host, strconv.Itoa(udpPort))
	}
	if strings.TrimSpace(httpOverride) != "" {
		cfg.HTTPAddr = strings.TrimSpace(httpOverride)
	}
	if strings.TrimSpace(udpOverride) != "" {
		cfg.UDPAddr = strings.TrimSpace(udpOverride)
		host, _, err := net.SplitHostPort(cfg.UDPAddr)
		if err == nil {
			if ip := net.ParseIP(host); ip != nil {
				if ip.To4() != nil {
					cfg.UDPNetwork = "udp4"
				} else {
					cfg.UDPNetwork = "udp6"
				}
			}
		}
	}
	return cfg, nil
}
