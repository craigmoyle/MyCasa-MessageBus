package route

import (
	"io"
	"net"
	"time"

	"github.com/IceWhaleTech/CasaOS-Common/utils/logger"
	"github.com/gobwas/ws"
	"github.com/labstack/echo/v4"
	"go.uber.org/zap"
)

var streamPingInterval = 30 * time.Second // var for tests

const (
	streamWriteTimeout = 10 * time.Second
	streamMaxInbound   = 4096 // clients only send control frames
)

// SubscribeStreamWS streams every event and action, one JSON text frame each.
func (r *APIRoute) SubscribeStreamWS(c echo.Context) error {
	conn, rw, _, err := ws.UpgradeHTTP(c.Request(), c.Response())
	if err != nil {
		logger.Info("stream websocket upgrade failed", zap.Error(err))
		return nil // the upgrader has already answered the client
	}

	stream := r.services.StreamService
	messages := stream.Subscribe()
	interval := streamPingInterval

	go func() {
		defer conn.Close()
		defer stream.Unsubscribe(messages)
		// a client that misses two pings is gone
		readStream(conn, rw.Reader, interval*5/2)
	}()
	go writeStream(conn, messages, interval)

	return nil
}

// writeStreamFrame uses a single Write, so the reader and writer goroutines cannot interleave frames.
func writeStreamFrame(conn net.Conn, frame ws.Frame) error {
	data, err := ws.CompileFrame(frame)
	if err != nil {
		return err
	}
	if err := conn.SetWriteDeadline(time.Now().Add(streamWriteTimeout)); err != nil {
		return err
	}
	_, err = conn.Write(data)
	return err
}

func writeStream(conn net.Conn, messages <-chan []byte, interval time.Duration) {
	defer conn.Close() // also ends the reader

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		var frame ws.Frame
		select {
		case message, ok := <-messages:
			if !ok {
				return
			}
			frame = ws.NewTextFrame(message)
		case <-ticker.C:
			frame = ws.NewPingFrame(nil)
		}

		if err := writeStreamFrame(conn, frame); err != nil {
			return
		}
	}
}

// readStream answers control frames and returns when the client closes, errors or goes silent.
func readStream(conn net.Conn, reader io.Reader, timeout time.Duration) {
	for {
		if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			return
		}

		header, err := ws.ReadHeader(reader)
		if err != nil || header.Length > streamMaxInbound {
			return
		}

		payload := make([]byte, header.Length)
		if _, err := io.ReadFull(reader, payload); err != nil {
			return
		}
		if header.Masked {
			ws.Cipher(payload, header.Mask, 0)
		}

		switch header.OpCode {
		case ws.OpClose:
			_ = writeStreamFrame(conn, ws.NewCloseFrame(payload))
			return
		case ws.OpPing:
			if err := writeStreamFrame(conn, ws.NewPongFrame(payload)); err != nil {
				return
			}
		}
	}
}
