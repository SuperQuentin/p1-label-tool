package templates

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// QR payload kinds.
const (
	PayloadWiFi   = "wifi"
	PayloadVCard  = "vcard"
	PayloadMailto = "mailto"
	PayloadSMS    = "sms"
)

// payloadParams lists the parameters each payload kind understands.
var payloadParams = map[string][]string{
	PayloadWiFi:   {"ssid", "password", "security", "hidden"},
	PayloadVCard:  {"name", "org", "phone", "email", "url"},
	PayloadMailto: {"to", "subject", "body"},
	PayloadSMS:    {"number", "message"},
}

// PayloadKinds lists the payload kinds in display order.
func PayloadKinds() []string { return []string{PayloadWiFi, PayloadVCard, PayloadMailto, PayloadSMS} }

// BuildPayload builds the QR content of a payload kind from its parameters.
func BuildPayload(kind string, p map[string]string) (string, error) {
	get := func(k string) string { return strings.TrimSpace(p[k]) }
	switch kind {
	case PayloadWiFi:
		sec := get("security")
		if sec == "" {
			sec = "WPA"
		}
		hidden := strings.EqualFold(get("hidden"), "true")
		return WiFi(get("ssid"), p["password"], sec, hidden)
	case PayloadVCard:
		return VCard(get("name"), get("org"), get("phone"), get("email"), get("url"))
	case PayloadMailto:
		return Mailto(get("to"), p["subject"], p["body"])
	case PayloadSMS:
		return SMS(get("number"), p["message"])
	}
	return "", fmt.Errorf("Unknown QR payload kind %q (use wifi, vcard, mailto or sms).", kind)
}

// wifiEscape escapes the characters that are special in a Wi-Fi QR code: \ ; , : and ".
func wifiEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\;,:"`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// WiFi returns the Wi-Fi join code WIFI:T:WPA;S:ssid;P:password;H:false;; . security is
// WPA, WEP or nopass (WPA2 and WPA3 are WPA); without a password the network is open.
func WiFi(ssid, password, security string, hidden bool) (string, error) {
	if ssid == "" {
		return "", errors.New("A Wi-Fi code needs the network name (SSID).")
	}
	switch strings.ToUpper(security) {
	case "WPA", "WPA2", "WPA3", "SAE":
		security = "WPA"
	case "WEP":
		security = "WEP"
	case "NOPASS", "NONE", "":
		security, password = "nopass", ""
	default:
		return "", fmt.Errorf("Unknown Wi-Fi security %q (use WPA, WEP or nopass).", security)
	}
	if password == "" {
		security = "nopass"
	}
	var b strings.Builder
	b.WriteString("WIFI:T:" + security + ";S:" + wifiEscape(ssid) + ";")
	if password != "" {
		b.WriteString("P:" + wifiEscape(password) + ";")
	}
	fmt.Fprintf(&b, "H:%t;;", hidden)
	return b.String(), nil
}

// vcardEscape escapes a vCard 3.0 text value: backslash, comma, semicolon and new lines.
func vcardEscape(s string) string {
	s = strings.NewReplacer(`\`, `\\`, ",", `\,`, ";", `\;`, "\r\n", `\n`, "\n", `\n`, "\r", `\n`).Replace(s)
	return s
}

func oneLine(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

// VCard returns a vCard 3.0 for a contact; name is the full name ("Anna Muller"), the
// last word being taken as the family name. Empty fields are left out.
func VCard(name, org, phone, email, url string) (string, error) {
	if name == "" {
		return "", errors.New("A contact needs a name.")
	}
	family, given := name, ""
	if i := strings.LastIndex(name, " "); i >= 0 {
		family, given = name[i+1:], strings.TrimSpace(name[:i])
	}
	lines := []string{"BEGIN:VCARD", "VERSION:3.0",
		"N:" + vcardEscape(family) + ";" + vcardEscape(given) + ";;;",
		"FN:" + vcardEscape(name)}
	if org != "" {
		lines = append(lines, "ORG:"+vcardEscape(org))
	}
	if phone != "" {
		lines = append(lines, "TEL:"+oneLine(phone))
	}
	if email != "" {
		lines = append(lines, "EMAIL:"+oneLine(email))
	}
	if url != "" {
		lines = append(lines, "URL:"+oneLine(url))
	}
	lines = append(lines, "END:VCARD")
	return strings.Join(lines, "\r\n"), nil
}

// mailEscape percent-encodes a mailto query value (a space is %20, a new line %0D%0A).
func mailEscape(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// Mailto returns a mailto: link with an optional URL-encoded subject and body.
func Mailto(to, subject, body string) (string, error) {
	to = strings.ReplaceAll(to, " ", "")
	if to == "" {
		return "", errors.New("A mail code needs a recipient.")
	}
	out := "mailto:" + strings.NewReplacer("?", "%3F", "&", "%26", "#", "%23", "%", "%25").Replace(to)
	sep := "?"
	if subject != "" {
		out += sep + "subject=" + mailEscape(subject)
		sep = "&"
	}
	if body != "" {
		out += sep + "body=" + mailEscape(body)
	}
	return out, nil
}

// SMS returns an SMSTO: link: SMSTO:number:message.
func SMS(number, message string) (string, error) {
	number = strings.NewReplacer(" ", "", ":", "").Replace(number)
	if number == "" {
		return "", errors.New("An SMS code needs a phone number.")
	}
	return "SMSTO:" + number + ":" + message, nil
}
