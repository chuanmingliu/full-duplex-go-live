package tools

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const FillerServiceName = "filler-service"
const DefaultFillerService = `{
  "enabled": false,
  "prompt": "对方即将说完。根据最近对话和当前听到的话，为主回答自然地起个头。只输出一个两到四字的短语，如“明白了”或“听到了”。不要把两个开场短语连在一起。避免连续重复，不回答问题，不声称已办理、已计算或已改好。无需开场时只输出 SILENCE。"
}`

const BackchannelServiceName = "backchannel-service"
const DefaultBackchannelService = `{
  "enabled": true,
  "prompt": "你在倾听电话里的对方，对方还没有说完。结合最近对话和当前听到的片段，只输出一句极短、自然的倾听回应，例如嗯、我在听。不要回答问题、承诺或打断，不需要回应时只输出 SILENCE。"
}`

type BackchannelService struct {
	Enabled bool   `json:"enabled"`
	Prompt  string `json:"prompt"`
	Version int    `json:"-"`
	AfterMS int    `json:"after_ms,omitempty"`
	EveryMS int    `json:"every_ms,omitempty"`
}

func ParseBackchannelService(raw []byte) (BackchannelService, error) {
	var c BackchannelService
	if err := json.Unmarshal(raw, &c); err != nil {
		return c, err
	}
	c.Prompt = strings.TrimSpace(c.Prompt)
	if c.Prompt == "" || len([]rune(c.Prompt)) > 8000 {
		return c, fmt.Errorf("prompt must contain 1–8000 characters")
	}
	if c.AfterMS < 0 || c.EveryMS < 0 {
		return c, fmt.Errorf("timing values must be nonnegative milliseconds")
	}
	return c, nil
}

func FetchBackchannelService(base, token string, timeout time.Duration) (BackchannelService, error) {
	return fetchPhraseService(base, token, BackchannelServiceName, timeout)
}

func FetchFillerService(base, token string, timeout time.Duration) (BackchannelService, error) {
	return fetchPhraseService(base, token, FillerServiceName, timeout)
}

func fetchPhraseService(base, token, name string, timeout time.Duration) (BackchannelService, error) {
	raw, version, err := fetchPanelConfig(base, token, name, timeout)
	if err != nil {
		return BackchannelService{}, err
	}
	c, err := ParseBackchannelService(raw)
	c.Version = version
	return c, err
}
