package server

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// wsStreamMux multiplexes independent bidirectional byte streams (net.Conn) over one
// gorilla/websocket connection (#6756). Zero external dependencies; carries HTTP/1.1,
// SSE, and WebSocket upgrades transparently through port-443 NAT/ALB/proxies.
const (
	wsMuxFrameHeaderLen  = 9
	wsMuxMaxPayloadBytes = 32 * 1024
	wsMuxInitialWindow   = 256 * 1024
	wsMuxPingInterval    = 20 * time.Second
	wsMuxPongTimeout     = 45 * time.Second

	wsMuxTypeOpen   byte = 1
	wsMuxTypeData   byte = 2
	wsMuxTypeFin    byte = 3
	wsMuxTypeReset  byte = 4
	wsMuxTypeWindow byte = 5
)

var (
	errWSMuxClosed = errors.New("remote machine tunnel closed")
)

type wsMuxAddr string

func (a wsMuxAddr) Network() string { return "wsmux" }
func (a wsMuxAddr) String() string  { return string(a) }

type wsStreamMux struct {
	ws       *websocket.Conn
	isServer bool

	writeMu sync.Mutex
	mu      sync.Mutex
	streams map[uint32]*wsMuxStream
	nextID  uint32
	closed  bool

	acceptCh chan *wsMuxStream
	doneCh   chan struct{}
	closeErr atomic.Value
}

func newWSStreamMux(ws *websocket.Conn, isServer bool) *wsStreamMux {
	startID := uint32(1)
	if isServer {
		startID = 2
	}
	m := &wsStreamMux{
		ws:       ws,
		isServer: isServer,
		streams:  make(map[uint32]*wsMuxStream),
		nextID:   startID,
		acceptCh: make(chan *wsMuxStream, 64),
		doneCh:   make(chan struct{}),
	}
	ws.SetReadLimit(wsMuxMaxPayloadBytes + wsMuxFrameHeaderLen + 1024)
	_ = ws.SetReadDeadline(time.Now().Add(wsMuxPongTimeout))
	ws.SetPongHandler(func(string) error {
		return ws.SetReadDeadline(time.Now().Add(wsMuxPongTimeout))
	})
	go m.readLoop()
	go m.keepaliveLoop()
	return m
}

func (m *wsStreamMux) Done() <-chan struct{} { return m.doneCh }

func (m *wsStreamMux) IsClosed() bool {
	select {
	case <-m.doneCh:
		return true
	default:
		return false
	}
}

func (m *wsStreamMux) Close() error {
	return m.closeWithErr(errWSMuxClosed)
}

func (m *wsStreamMux) closeWithErr(cause error) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	if cause != nil {
		m.closeErr.Store(cause)
	}
	streams := make([]*wsMuxStream, 0, len(m.streams))
	for _, s := range m.streams {
		streams = append(streams, s)
	}
	m.streams = map[uint32]*wsMuxStream{}
	close(m.doneCh)
	m.mu.Unlock()

	for _, s := range streams {
		s.remoteReset()
	}
	return m.ws.Close()
}

func (m *wsStreamMux) writeFrame(frameType byte, streamID uint32, payload []byte) error {
	buf := make([]byte, wsMuxFrameHeaderLen+len(payload))
	buf[0] = frameType
	binary.BigEndian.PutUint32(buf[1:5], streamID)
	binary.BigEndian.PutUint32(buf[5:9], uint32(len(payload)))
	copy(buf[wsMuxFrameHeaderLen:], payload)

	m.writeMu.Lock()
	defer m.writeMu.Unlock()
	if m.IsClosed() {
		return errWSMuxClosed
	}
	_ = m.ws.SetWriteDeadline(time.Now().Add(15 * time.Second))
	err := m.ws.WriteMessage(websocket.BinaryMessage, buf)
	if err != nil {
		go m.closeWithErr(err)
	}
	return err
}

func (m *wsStreamMux) keepaliveLoop() {
	ticker := time.NewTicker(wsMuxPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-m.doneCh:
			return
		case <-ticker.C:
			m.writeMu.Lock()
			if m.IsClosed() {
				m.writeMu.Unlock()
				return
			}
			err := m.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(10*time.Second))
			m.writeMu.Unlock()
			if err != nil {
				_ = m.closeWithErr(err)
				return
			}
		}
	}
}

func (m *wsStreamMux) readLoop() {
	for {
		msgType, data, err := m.ws.ReadMessage()
		if err != nil {
			_ = m.closeWithErr(err)
			return
		}
		_ = m.ws.SetReadDeadline(time.Now().Add(wsMuxPongTimeout))
		if msgType != websocket.BinaryMessage || len(data) < wsMuxFrameHeaderLen {
			continue
		}
		frameType := data[0]
		streamID := binary.BigEndian.Uint32(data[1:5])
		payloadLen := binary.BigEndian.Uint32(data[5:9])
		if int(payloadLen) != len(data)-wsMuxFrameHeaderLen {
			_ = m.closeWithErr(errors.New("malformed tunnel frame"))
			return
		}
		payload := data[wsMuxFrameHeaderLen:]

		switch frameType {
		case wsMuxTypeOpen:
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				return
			}
			if _, exists := m.streams[streamID]; exists {
				m.mu.Unlock()
				_ = m.writeFrame(wsMuxTypeReset, streamID, nil)
				continue
			}
			s := newWSMuxStream(m, streamID)
			m.streams[streamID] = s
			m.mu.Unlock()
			select {
			case m.acceptCh <- s:
			case <-m.doneCh:
				return
			default:
				m.removeStream(streamID)
				_ = m.writeFrame(wsMuxTypeReset, streamID, nil)
			}
		case wsMuxTypeData:
			s := m.getStream(streamID)
			if s == nil {
				_ = m.writeFrame(wsMuxTypeReset, streamID, nil)
				continue
			}
			cp := make([]byte, len(payload))
			copy(cp, payload)
			s.pushData(cp)
		case wsMuxTypeFin:
			if s := m.getStream(streamID); s != nil {
				s.remoteFin()
			}
		case wsMuxTypeReset:
			if s := m.removeStream(streamID); s != nil {
				s.remoteReset()
			}
		case wsMuxTypeWindow:
			if len(payload) == 4 {
				delta := binary.BigEndian.Uint32(payload)
				if s := m.getStream(streamID); s != nil {
					s.addSendWindow(int(delta))
				}
			}
		}
	}
}

func (m *wsStreamMux) getStream(id uint32) *wsMuxStream {
	m.mu.Lock()
	s := m.streams[id]
	m.mu.Unlock()
	return s
}

func (m *wsStreamMux) removeStream(id uint32) *wsMuxStream {
	m.mu.Lock()
	s := m.streams[id]
	delete(m.streams, id)
	m.mu.Unlock()
	return s
}

func (m *wsStreamMux) OpenStream(ctx context.Context) (net.Conn, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, errWSMuxClosed
	}
	id := m.nextID
	m.nextID += 2
	s := newWSMuxStream(m, id)
	m.streams[id] = s
	m.mu.Unlock()

	if err := m.writeFrame(wsMuxTypeOpen, id, nil); err != nil {
		m.removeStream(id)
		return nil, err
	}
	return s, nil
}

func (m *wsStreamMux) DialContext(ctx context.Context, _, _ string) (net.Conn, error) {
	return m.OpenStream(ctx)
}

func (m *wsStreamMux) AcceptStream() (net.Conn, error) {
	select {
	case s := <-m.acceptCh:
		return s, nil
	case <-m.doneCh:
		return nil, errWSMuxClosed
	}
}

// Listener adapts a wsStreamMux into a net.Listener for http.Server.
func (m *wsStreamMux) Listener() net.Listener {
	return &wsMuxListener{mux: m}
}

type wsMuxListener struct {
	mux *wsStreamMux
}

func (l *wsMuxListener) Accept() (net.Conn, error) { return l.mux.AcceptStream() }
func (l *wsMuxListener) Close() error              { return l.mux.Close() }
func (l *wsMuxListener) Addr() net.Addr            { return wsMuxAddr("wsmux") }

type wsMuxStream struct {
	mux *wsStreamMux
	id  uint32

	mu            sync.Mutex
	readBuf       []byte
	readEOF       bool
	reset         bool
	writeClosed   bool
	localClosed   bool
	sendWindow    int
	readDeadline  time.Time
	writeDeadline time.Time

	readNotify  chan struct{}
	writeNotify chan struct{}
}

func newWSMuxStream(mux *wsStreamMux, id uint32) *wsMuxStream {
	return &wsMuxStream{
		mux:         mux,
		id:          id,
		sendWindow:  wsMuxInitialWindow,
		readNotify:  make(chan struct{}, 1),
		writeNotify: make(chan struct{}, 1),
	}
}

func notifyChan(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *wsMuxStream) pushData(data []byte) {
	s.mu.Lock()
	if s.reset || s.localClosed {
		s.mu.Unlock()
		return
	}
	s.readBuf = append(s.readBuf, data...)
	s.mu.Unlock()
	notifyChan(s.readNotify)
}

func (s *wsMuxStream) remoteFin() {
	s.mu.Lock()
	s.readEOF = true
	bothDone := s.localClosed
	s.mu.Unlock()
	notifyChan(s.readNotify)
	if bothDone {
		s.mux.removeStream(s.id)
	}
}

func (s *wsMuxStream) remoteReset() {
	s.mu.Lock()
	s.reset = true
	s.readEOF = true
	s.mu.Unlock()
	notifyChan(s.readNotify)
	notifyChan(s.writeNotify)
}

func (s *wsMuxStream) addSendWindow(delta int) {
	if delta <= 0 {
		return
	}
	s.mu.Lock()
	s.sendWindow += delta
	s.mu.Unlock()
	notifyChan(s.writeNotify)
}

func (s *wsMuxStream) Read(p []byte) (int, error) {
	for {
		s.mu.Lock()
		if len(s.readBuf) > 0 {
			n := copy(p, s.readBuf)
			s.readBuf = s.readBuf[n:]
			if len(s.readBuf) == 0 {
				s.readBuf = nil
			}
			closed := s.localClosed || s.reset
			s.mu.Unlock()
			if !closed && n > 0 {
				var win [4]byte
				binary.BigEndian.PutUint32(win[:], uint32(n))
				_ = s.mux.writeFrame(wsMuxTypeWindow, s.id, win[:])
			}
			return n, nil
		}
		if s.reset {
			s.mu.Unlock()
			return 0, io.EOF
		}
		if s.readEOF || s.localClosed {
			s.mu.Unlock()
			return 0, io.EOF
		}
		dl := s.readDeadline
		s.mu.Unlock()

		var timer *time.Timer
		var timeoutCh <-chan time.Time
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return 0, context.DeadlineExceeded
			}
			timer = time.NewTimer(rem)
			timeoutCh = timer.C
		}
		select {
		case <-s.readNotify:
			if timer != nil {
				timer.Stop()
			}
		case <-s.mux.doneCh:
			if timer != nil {
				timer.Stop()
			}
			return 0, io.EOF
		case <-timeoutCh:
			return 0, context.DeadlineExceeded
		}
	}
}

func (s *wsMuxStream) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		s.mu.Lock()
		if s.localClosed || s.writeClosed || s.reset {
			s.mu.Unlock()
			return total, net.ErrClosed
		}
		avail := s.sendWindow
		dl := s.writeDeadline
		if avail > 0 {
			chunk := len(p)
			if chunk > avail {
				chunk = avail
			}
			if chunk > wsMuxMaxPayloadBytes {
				chunk = wsMuxMaxPayloadBytes
			}
			s.sendWindow -= chunk
			s.mu.Unlock()
			if err := s.mux.writeFrame(wsMuxTypeData, s.id, p[:chunk]); err != nil {
				return total, err
			}
			total += chunk
			p = p[chunk:]
			continue
		}
		s.mu.Unlock()

		var timer *time.Timer
		var timeoutCh <-chan time.Time
		if !dl.IsZero() {
			rem := time.Until(dl)
			if rem <= 0 {
				return total, context.DeadlineExceeded
			}
			timer = time.NewTimer(rem)
			timeoutCh = timer.C
		}
		select {
		case <-s.writeNotify:
			if timer != nil {
				timer.Stop()
			}
		case <-s.mux.doneCh:
			if timer != nil {
				timer.Stop()
			}
			return total, errWSMuxClosed
		case <-timeoutCh:
			return total, context.DeadlineExceeded
		}
	}
	return total, nil
}

// CloseWrite half-closes the write side by sending FIN while keeping reads open.
func (s *wsMuxStream) CloseWrite() error {
	s.mu.Lock()
	if s.writeClosed || s.localClosed {
		s.mu.Unlock()
		return nil
	}
	s.writeClosed = true
	s.mu.Unlock()
	notifyChan(s.writeNotify)
	return s.mux.writeFrame(wsMuxTypeFin, s.id, nil)
}

func (s *wsMuxStream) Close() error {
	s.mu.Lock()
	if s.localClosed {
		s.mu.Unlock()
		return nil
	}
	sendFin := !s.writeClosed
	s.localClosed = true
	s.writeClosed = true
	bothDone := s.readEOF || s.reset
	s.mu.Unlock()
	notifyChan(s.readNotify)
	notifyChan(s.writeNotify)
	if sendFin {
		_ = s.mux.writeFrame(wsMuxTypeFin, s.id, nil)
	}
	if bothDone {
		s.mux.removeStream(s.id)
	}
	return nil
}

func (s *wsMuxStream) LocalAddr() net.Addr  { return wsMuxAddr("local") }
func (s *wsMuxStream) RemoteAddr() net.Addr { return wsMuxAddr("remote") }

func (s *wsMuxStream) SetDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.writeDeadline = t
	s.mu.Unlock()
	notifyChan(s.readNotify)
	notifyChan(s.writeNotify)
	return nil
}

func (s *wsMuxStream) SetReadDeadline(t time.Time) error {
	s.mu.Lock()
	s.readDeadline = t
	s.mu.Unlock()
	notifyChan(s.readNotify)
	return nil
}

func (s *wsMuxStream) SetWriteDeadline(t time.Time) error {
	s.mu.Lock()
	s.writeDeadline = t
	s.mu.Unlock()
	notifyChan(s.writeNotify)
	return nil
}
