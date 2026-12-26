package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

type ConfigSettings struct {
	Host           string `json:"host"`
	Protocol       string `json:"protocol"`
	VerifyTLS      bool   `json:"verify_tls,omitempty"`
	Interval       string `json:"interval"`
	ApiKey         string `json:"api_key"`
	SkipSelfUpdate bool   `json:"skip_self_update,omitempty"`
	ReleaseURL     string `json:"release_url,omitempty"`
}

const hostedAPI = "sysward.com"

// Only the public API on its standard HTTPS port is hosted. Private DNS
// names and custom ports retain the appliance operator's explicit policy.
func (s ConfigSettings) hosted() bool {
	host := strings.TrimSuffix(strings.TrimSuffix(s.Host, ":443"), ".")
	return strings.EqualFold(host, hostedAPI)
}

type Config interface {
	fetchJobUrl(string) string
	fetchJobPostbackUrl() string
	agentCheckinUrl() string
	agentPingUrl() string
	unregisterAgentUrl() string
	SetProtocol(string)
	Config() ConfigSettings
}

type SyswardConfig struct {
	AgentConfig ConfigSettings
}

func NewConfig(filepath string) ConfigSettings {
	var err error
	config := ConfigSettings{}
	file, err := fileReader.ReadFile(filepath)

	// config_json := string(file)
	err = json.Unmarshal(file, &config)
	if err != nil {
		panic(err)
	}

	return config
}

func (c SyswardConfig) Config() ConfigSettings {
	return c.AgentConfig
}

func (c SyswardConfig) SetProtocol(protocol string) {
	c.AgentConfig.Protocol = protocol
}

// fetchJobUrl is the address the agent asks for its jobs at. It says what
// this binary can do beyond what every agent does (capabilities, a
// comma-separated list), so that the server hands a job such as a restart
// only to a binary that knows it: the check-in says the same, and an agent
// asks for jobs before it checks in.
func (c SyswardConfig) fetchJobUrl(uid string) string {
	address := fmt.Sprintf("%s://%s/api/v1/jobs?uid=%s&api_key=%s", c.AgentConfig.Protocol, c.AgentConfig.Host, uid, c.AgentConfig.ApiKey)
	if capabilities := agentCapabilities(); len(capabilities) > 0 {
		address += "&capabilities=" + strings.Join(capabilities, ",")
	}
	return address
}

func (c SyswardConfig) unregisterAgentUrl() string {
	return fmt.Sprintf("%s://%s/api/v1/unregister?api_key=%s", c.AgentConfig.Protocol, c.AgentConfig.Host, c.AgentConfig.ApiKey)
}

func (c SyswardConfig) fetchJobPostbackUrl() string {
	return fmt.Sprintf("%s://%s/api/v1/postback?api_key=%s", c.AgentConfig.Protocol, c.AgentConfig.Host, c.AgentConfig.ApiKey)
}

func (c SyswardConfig) agentPingUrl() string {
	return fmt.Sprintf("%s://%s/api/v1/ping?api_key=%s", c.AgentConfig.Protocol, c.AgentConfig.Host, c.AgentConfig.ApiKey)
}

func (c SyswardConfig) agentCheckinUrl() string {
	return fmt.Sprintf("%s://%s/api/v1/agent?api_key=%s", c.AgentConfig.Protocol, c.AgentConfig.Host, c.AgentConfig.ApiKey)
}
