package bilibili

import (
	"encoding/json"
	"testing"
)

func TestBuvidFingerprintVectors(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{input: "", want: "24700f9f1986800ab4fcc880530dd0ed"},
		{input: "a", want: "4ca5e27cea02e8c25578e2936b0061e4"},
		{input: "hello", want: "e4c67dbb6870107c1129fe575d609dfb"},
		{input: "0123456789abcdef", want: "bd96b791c5d8e195dea62ef6707241b6"},
		{input: "0123456789abcdefg", want: "2bac69e7b33aff5167db12a8f2534bcd"},
	}

	for _, test := range tests {
		t.Run(test.input, func(t *testing.T) {
			if got := genBuvidFP([]byte(test.input), 31); got != test.want {
				t.Fatalf("genBuvidFP(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestBuildActivationPayload(t *testing.T) {
	payload, err := buildActivationPayload(
		"00000000-0000-4000-8000-000000000000",
		"https://t.bilibili.com/1276360385150058504",
		defaultSPMPrefix,
	)
	if err != nil {
		t.Fatal(err)
	}

	var parsed activationPayload
	if err := json.Unmarshal(payload, &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Version != 1 {
		t.Fatalf("version = %d, want 1", parsed.Version)
	}
	if parsed.DeviceID != "00000000-0000-4000-8000-000000000000" {
		t.Fatalf("device id = %q", parsed.DeviceID)
	}
	if parsed.URL == "" || parsed.SPM != defaultSPMPrefix+".fp.risk" {
		t.Fatalf("unexpected activation fields: %+v", parsed)
	}
	if parsed.BrowserData.Platform != "Win32" || parsed.BrowserData.Canvas == "" || parsed.BrowserData.PNGEnd == "" {
		t.Fatalf("unexpected browser fingerprint: %+v", parsed.BrowserData)
	}
}
