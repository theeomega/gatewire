// Package protocol provides transport utilities for the control protocol
package protocol

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	// Larger buffers reduce syscall overhead at scale
	transportReadBufSize  = 32 * 1024 // 32 KB
	transportWriteBufSize = 32 * 1024 // 32 KB
	maxMessageSize        = 10 * 1024 * 1024 // 10 MB
)

// reusable byte pool for Receive allocations
var msgBufPool = sync.Pool{
	New: func() interface{} {
		b := make([]byte, 4096)
		return &b
	},
}

// Transport handles message framing over a connection
// Uses length-prefixed framing: 4-byte big-endian length + message
type Transport struct {
	conn   net.Conn
	reader *bufio.Reader
	writer *bufio.Writer
	mu     sync.Mutex
}

// NewTransport creates a new transport over the given connection
func NewTransport(conn net.Conn) *Transport {
	return &Transport{
		conn:   conn,
		reader: bufio.NewReaderSize(conn, transportReadBufSize),
		writer: bufio.NewWriterSize(conn, transportWriteBufSize),
	}
}

// Send sends a message over the transport
func (t *Transport) Send(msg *Message) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	data, err := msg.Encode()
	if err != nil {
		return fmt.Errorf("failed to encode message: %w", err)
	}

	// Write length prefix (4 bytes, big-endian)
	length := uint32(len(data))
	if err := binary.Write(t.writer, binary.BigEndian, length); err != nil {
		return fmt.Errorf("failed to write length: %w", err)
	}

	// Write message data
	if _, err := t.writer.Write(data); err != nil {
		return fmt.Errorf("failed to write data: %w", err)
	}

	// Flush the buffer
	if err := t.writer.Flush(); err != nil {
		return fmt.Errorf("failed to flush: %w", err)
	}

	return nil
}

// Receive receives a message from the transport
func (t *Transport) Receive() (*Message, error) {
	// Read length prefix
	var length uint32
	if err := binary.Read(t.reader, binary.BigEndian, &length); err != nil {
		if err == io.EOF {
			return nil, err
		}
		return nil, fmt.Errorf("failed to read length: %w", err)
	}

	// Sanity check on length
	if length > maxMessageSize {
		return nil, fmt.Errorf("message too large: %d bytes", length)
	}

	// Use pooled buffer if it fits, otherwise allocate
	var data []byte
	if length <= 4096 {
		bufp := msgBufPool.Get().(*[]byte)
		buf := *bufp
		if int(length) <= len(buf) {
			data = buf[:length]
		} else {
			data = make([]byte, length)
		}
		if _, err := io.ReadFull(t.reader, data); err != nil {
			msgBufPool.Put(bufp)
			return nil, fmt.Errorf("failed to read data: %w", err)
		}
		msg, err := DecodeMessage(data)
		msgBufPool.Put(bufp)
		return msg, err
	}

	data = make([]byte, length)
	if _, err := io.ReadFull(t.reader, data); err != nil {
		return nil, fmt.Errorf("failed to read data: %w", err)
	}

	return DecodeMessage(data)
}

// SetDeadline sets a deadline on the underlying connection for the next I/O.
func (t *Transport) SetDeadline(d time.Time) error {
	return t.conn.SetDeadline(d)
}

// Close closes the underlying connection
func (t *Transport) Close() error {
	return t.conn.Close()
}

// Reader returns the underlying buffered reader.
// Use this to drain any bytes that were pre-read beyond the last framed message
// before handing the raw conn off to a byte-level bridge.
func (t *Transport) Reader() *bufio.Reader {
	return t.reader
}

// Conn returns the underlying connection
func (t *Transport) Conn() net.Conn {
	return t.conn
}

// SendMessage is a helper to create and send a message in one call
func (t *Transport) SendMessage(msgType string, payload interface{}) error {
	msg, err := NewMessage(msgType, payload)
	if err != nil {
		return err
	}
	return t.Send(msg)
}

// RemoteAddr returns the remote address of the connection
func (t *Transport) RemoteAddr() net.Addr {
	return t.conn.RemoteAddr()
}
