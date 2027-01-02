// Copyright 2027 The nemo Authors
// SPDX-License-Identifier: Apache-2.0

package proto

// TailscaleOptions is sent only to the owner's local server. AuthKey is
// consumed on startup. It is never a status, event or persistence field.
type TailscaleOptions struct {
	AllowMembers  bool     `json:"allow_tailnet_members"`
	Outbound      bool     `json:"outbound,omitempty"`
	Hostname      string   `json:"hostname,omitempty"`
	ControlURL    string   `json:"control_url,omitempty"`
	AdvertiseTags []string `json:"advertise_tags,omitempty"`
	AuthKey       string   `json:"auth_key,omitempty"`
}

type TailscaleStatus struct {
	State        string          `json:"state"`
	DNSName      string          `json:"dns_name,omitempty"`
	Tailnet      string          `json:"tailnet_name,omitempty"`
	Account      *TailnetAccount `json:"account,omitempty"`
	AuthURL      string          `json:"auth_url,omitempty"`
	AllowMembers bool            `json:"allow_tailnet_members"`
	Tags         []string        `json:"tags,omitempty"`
	HTTPS        *TailnetHTTPS   `json:"https,omitempty"`
	ControlURL   string          `json:"control_url,omitempty"`
	Outbound     bool            `json:"outbound,omitempty"`
	Error        string          `json:"error,omitempty"`
}
type TailnetAccount struct {
	LoginName string `json:"login_name"`
}
type TailnetHTTPS struct {
	State string `json:"state"`
	URL   string `json:"url,omitempty"`
}
type TailnetReply struct {
	Status TailscaleStatus `json:"tailscale"`
}

type PairingStatus struct {
	State     string       `json:"state"`
	OpenUntil string       `json:"open_until,omitempty"`
	Request   *PairRequest `json:"request,omitempty"`
	Devices   []PairDevice `json:"devices,omitempty"`
	Guests    []PairGuest  `json:"guests,omitempty"`
	Error     string       `json:"error,omitempty"`
}
type PairDevice struct {
	ID        string `json:"id"`
	Name      string `json:"name,omitempty"`
	PairedAt  string `json:"paired_at"`
	Connected bool   `json:"connected,omitempty"`
}
type PairGuest struct {
	ID         string `json:"id"`
	ClientID   string `json:"client_id"`
	AdmittedAt string `json:"admitted_at"`
	Connected  bool   `json:"connected,omitempty"`
}
type PairRequest struct {
	DeviceID    string `json:"device_id"`
	Name        string `json:"name,omitempty"`
	Code        string `json:"code"`
	RequestedAt string `json:"requested_at"`
}
type PairReply struct {
	Status PairingStatus `json:"pairing"`
	Link   string        `json:"link,omitempty"`
}
type JoinReply struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Code     string `json:"code"`
	State    string `json:"state"`
	Endpoint string `json:"endpoint,omitempty"`
}
