package bilibili

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"math/bits"
	"net/url"
	"strconv"
	"time"
)

const (
	murmurC1 uint64 = 0x87c37b91114253d5
	murmurC2 uint64 = 0x4cf5ad432745937f
	murmurC3 uint64 = 0x52dce729
	murmurC4 uint64 = 0x38495ab5
)

type activationBrowserData struct {
	Platform    string  `json:"adca"`
	Canvas      string  `json:"13ab"`
	PNGEnd      string  `json:"bfe9"`
	AudioSignal float64 `json:"d02f"`
}

type activationPayload struct {
	Version     int                   `json:"3064"`
	Timestamp   string                `json:"5062"`
	URL         string                `json:"03bf"`
	SPM         string                `json:"39c8"`
	BrowserData activationBrowserData `json:"3c43"`
	DeviceID    string                `json:"df35"`
}

// The gateway accepts this activation JSON wrapped in a "payload" field and
// derives buvid_fp from the inner JSON bytes.
func buildActivationPayload(uuid, postURL, spmPrefix string) ([]byte, error) {
	canvas, err := randomCanvas()
	if err != nil {
		return nil, err
	}
	pngEnd, err := randomPNGEnd()
	if err != nil {
		return nil, err
	}
	audio, err := randomAudioSignal()
	if err != nil {
		return nil, err
	}

	payload := activationPayload{
		Version:   1,
		Timestamp: strconv.FormatInt(time.Now().UnixMilli(), 10),
		URL:       url.QueryEscape(postURL),
		SPM:       spmPrefix + ".fp.risk",
		BrowserData: activationBrowserData{
			Platform:    "Win32",
			Canvas:      canvas,
			PNGEnd:      pngEnd,
			AudioSignal: audio,
		},
		DeviceID: uuid,
	}
	return json.Marshal(payload)
}

func randomCanvas() (string, error) {
	random := make([]byte, 2)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	data := append(random, 0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0x00, 0xa0, 0x00, 0x00)
	return base64.StdEncoding.EncodeToString(data), nil
}

func randomPNGEnd() (string, error) {
	random := make([]byte, 36)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	data := make([]byte, 0, 44)
	data = append(data, random[:32]...)
	data = append(data, 0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D')
	data = append(data, random[32:]...)
	encoded := base64.StdEncoding.EncodeToString(data)
	if len(encoded) > 50 {
		encoded = encoded[len(encoded)-50:]
	}
	return encoded, nil
}

func randomAudioSignal() (float64, error) {
	var sample [1]byte
	if _, err := rand.Read(sample[:]); err != nil {
		return 0, err
	}
	return 124.04347 + float64(sample[0])/255*0.00001, nil
}

func genBuvidFP(payload []byte, seed uint64) string {
	h1, h2 := murmur3x64_128(payload, seed)
	return strconv.FormatUint(h1, 16) + strconv.FormatUint(h2, 16)
}

func murmur3x64_128(data []byte, seed uint64) (uint64, uint64) {
	h1, h2 := seed, seed
	total := len(data)

	for len(data) >= 16 {
		k1 := binary.LittleEndian.Uint64(data[:8])
		k2 := binary.LittleEndian.Uint64(data[8:16])
		h1 ^= bits.RotateLeft64(k1*murmurC1, 31) * murmurC2
		h1 = (bits.RotateLeft64(h1, 27)+h2)*5 + murmurC3
		h2 ^= bits.RotateLeft64(k2*murmurC2, 33) * murmurC1
		h2 = (bits.RotateLeft64(h2, 31)+h1)*5 + murmurC4
		data = data[16:]
	}

	var k1, k2 uint64
	switch len(data) {
	case 15:
		k2 ^= uint64(data[14]) << 48
		fallthrough
	case 14:
		k2 ^= uint64(data[13]) << 40
		fallthrough
	case 13:
		k2 ^= uint64(data[12]) << 32
		fallthrough
	case 12:
		k2 ^= uint64(data[11]) << 24
		fallthrough
	case 11:
		k2 ^= uint64(data[10]) << 16
		fallthrough
	case 10:
		k2 ^= uint64(data[9]) << 8
		fallthrough
	case 9:
		k2 ^= uint64(data[8])
		h2 ^= bits.RotateLeft64(k2*murmurC2, 33) * murmurC1
		fallthrough
	case 8:
		k1 ^= uint64(data[7]) << 56
		fallthrough
	case 7:
		k1 ^= uint64(data[6]) << 48
		fallthrough
	case 6:
		k1 ^= uint64(data[5]) << 40
		fallthrough
	case 5:
		k1 ^= uint64(data[4]) << 32
		fallthrough
	case 4:
		k1 ^= uint64(data[3]) << 24
		fallthrough
	case 3:
		k1 ^= uint64(data[2]) << 16
		fallthrough
	case 2:
		k1 ^= uint64(data[1]) << 8
		fallthrough
	case 1:
		k1 ^= uint64(data[0])
		h1 ^= bits.RotateLeft64(k1*murmurC1, 31) * murmurC2
	}

	h1 ^= uint64(total)
	h2 ^= uint64(total)
	h1 += h2
	h2 += h1
	h1 = fmix64(h1)
	h2 = fmix64(h2)
	h1 += h2
	h2 += h1
	return h1, h2
}

func fmix64(value uint64) uint64 {
	value ^= value >> 33
	value *= 0xff51afd7ed558ccd
	value ^= value >> 33
	value *= 0xc4ceb9fe1a85ec53
	value ^= value >> 33
	return value
}
