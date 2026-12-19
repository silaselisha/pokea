package builder

import (
	"errors"
	"regexp"
	"strings"
	"time"
)

// EAT is East Africa Time (UTC+3, no daylight saving), the zone M-Pesa timestamps use.
var EAT = time.FixedZone("EAT", 3*60*60)

func BaseUrlBuilder(environment string) string {
	// build the base URL based on the code running environment
	// for non existing environments use the default base URL
	var baseURL string

	switch environment {
	case "sandbox":
		baseURL = "https://sandbox.safaricom.co.ke"
	case "production":
		baseURL = "https://api.safaricom.co.ke"
	default:
		baseURL = "https://sandbox.safaricom.co.ke"
	}
	return baseURL
}

var kenyanMobile = regexp.MustCompile(`^254[71]\d{8}$`)

// PhoneNumberFormatter returns a Kenyan mobile number as 2547XXXXXXXX or 2541XXXXXXXX. It accepts
// 07…, 01…, 7…, 1…, 2547…, 2541… and +254… forms, with spaces or dashes.
func PhoneNumberFormatter(phoneNumber string) (string, error) {
	s := strings.NewReplacer(" ", "", "-", "").Replace(strings.TrimSpace(phoneNumber))
	s = strings.TrimPrefix(s, "+")
	switch {
	case len(s) == 10 && (strings.HasPrefix(s, "07") || strings.HasPrefix(s, "01")):
		s = "254" + s[1:]
	case len(s) == 9 && (s[0] == '7' || s[0] == '1'):
		s = "254" + s
	}
	if !kenyanMobile.MatchString(s) {
		return "", errors.New("invalid phone number")
	}
	return s, nil
}

// GenTimestamp returns the current time in East Africa Time as YYYYMMDDHHmmss, whatever the
// server's own time zone.
func GenTimestamp() string {
	return time.Now().In(EAT).Format("20060102150405")
}
