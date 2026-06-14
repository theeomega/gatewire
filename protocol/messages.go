// Package protocol defines the control protocol messages between client and server
package protocol

import (
	"encoding/json"
	"fmt"
)

// Message types
const (
	// Client -> Server
	MsgTypeAuth        = "AUTH"
	MsgTypeCreateTunnel = "CREATE_TUNNEL"
	MsgTypeHeartbeat   = "HEARTBEAT"
	MsgTypeDataDial    = "DATA_DIAL"
	MsgTypeDataReady   = "DATA_READY"  // pre-warm: client pre-dials a data conn
	MsgTypeCloseTunnel = "CLOSE_TUNNEL"

	// Server -> Client
	MsgTypeAuthOK      = "AUTH_OK"
	MsgTypeAuthError   = "AUTH_ERROR"
	MsgTypeTunnelOK    = "TUNNEL_OK"
	MsgTypeTunnelError = "TUNNEL_ERROR"
	MsgTypeIncoming    = "INCOMING"
	MsgTypeAssignConn  = "ASSIGN_CONN" // pre-warm: server assigns a ready conn
	MsgTypeError       = "ERROR"
	MsgTypePong        = "PONG"
)

// Tunnel types
const (
	TunnelTypeTCP   = "tcp"
	TunnelTypeHTTP  = "http"
	TunnelTypeHTTPS = "https"
)

// Message is the base wrapper for all protocol messages
type Message struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// NewMessage creates a new message with the given type and payload
func NewMessage(msgType string, payload interface{}) (*Message, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal payload: %w", err)
	}
	return &Message{
		Type:    msgType,
		Payload: data,
	}, nil
}

// ParsePayload parses the message payload into the given struct
func (m *Message) ParsePayload(v interface{}) error {
	return json.Unmarshal(m.Payload, v)
}

// Encode encodes the message to JSON bytes
func (m *Message) Encode() ([]byte, error) {
	return json.Marshal(m)
}

// DecodeMessage decodes a JSON message
func DecodeMessage(data []byte) (*Message, error) {
	var msg Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, fmt.Errorf("failed to unmarshal message: %w", err)
	}
	return &msg, nil
}

// ========== Client -> Server Messages ==========

// AuthRequest is sent by client to authenticate
type AuthRequest struct {
	Token         string `json:"token"`
	ClientVersion string `json:"client_version"`
}

// CreateTunnelRequest is sent by client to create a new tunnel
type CreateTunnelRequest struct {
	Type               string `json:"type"`                          // tcp, http, https
	LocalHost          string `json:"local_host"`                    // usually localhost
	LocalPort          int    `json:"local_port"`                    // port on client machine
	RequestedSubdomain string `json:"requested_subdomain,omitempty"` // for http/https
	RequestedPort      int    `json:"requested_port,omitempty"`      // for tcp
}

// HeartbeatRequest is sent periodically by client
type HeartbeatRequest struct {
	Timestamp int64 `json:"ts"`
}

// DataDialRequest is sent when client opens a data connection
type DataDialRequest struct {
	ConnID string `json:"conn_id"`
}

// DataReadyRequest is sent when client pre-warms a data connection (no connID yet).
// The server stores the connection in a per-client ready pool.
type DataReadyRequest struct {
	ClientID string `json:"client_id"`
}

// AssignConnRequest is sent by the server on a pre-warmed connection to
// assign it to an actual incoming request.
type AssignConnRequest struct {
	ConnID     string `json:"conn_id"`
	TunnelID   string `json:"tunnel_id"`
	Proto      string `json:"proto"`
	RemoteAddr string `json:"remote_addr,omitempty"`
}

// CloseTunnelRequest is sent to close a specific tunnel
type CloseTunnelRequest struct {
	TunnelID string `json:"tunnel_id"`
}

// ========== Server -> Client Messages ==========

// AuthOKResponse is sent when authentication succeeds
type AuthOKResponse struct {
	ClientID  string `json:"client_id"`           // user identity (e.g. email)
	SessionID string `json:"session_id,omitempty"` // unique per-connection ID used for pool keying
	Message   string `json:"message,omitempty"`
}

// AuthErrorResponse is sent when authentication fails
type AuthErrorResponse struct {
	Error string `json:"error"`
}

// TunnelOKResponse is sent when tunnel creation succeeds
type TunnelOKResponse struct {
	TunnelID   string `json:"tunnel_id"`
	PublicURL  string `json:"public_url,omitempty"`  // for http/https
	PublicPort int    `json:"public_port,omitempty"` // for tcp
	Type       string `json:"type"`
	LocalHost  string `json:"local_host"`            // echoed back for client tracking
	LocalPort  int    `json:"local_port"`            // echoed back for client tracking
}

// TunnelErrorResponse is sent when tunnel creation fails
type TunnelErrorResponse struct {
	Error     string `json:"error"`
	Type      string `json:"type,omitempty"`       // echoed back for client routing
	LocalPort int    `json:"local_port,omitempty"` // echoed back for client routing
}

// IncomingConnection notifies client of a new inbound connection
type IncomingConnection struct {
	TunnelID string `json:"tunnel_id"`
	ConnID   string `json:"conn_id"`
	Proto    string `json:"proto"` // tcp, http, https
	RemoteAddr string `json:"remote_addr,omitempty"`
}

// ErrorResponse is a generic error response
type ErrorResponse struct {
	Error string `json:"error"`
}

// PongResponse is sent in response to heartbeat
type PongResponse struct {
	Timestamp int64 `json:"ts"`
}
