// Package proxy implements transparent TCP port forwarding.
package proxy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"strconv"
	"sync"
	"time"
)

// Rule describes one IPv4/IPv6-to-local TCP/UDP forwarding rule.
type Rule struct {
	Name       string
	ListenAddr string
	TargetAddr string
}

// Server listens on IPv4 and IPv6 TCP/UDP sockets and forwards traffic to the
// corresponding local target.
type Server struct {
	rules       []Rule
	logger      *log.Logger
	dialTimeout time.Duration

	mu            sync.Mutex
	listeners     []net.Listener
	listenerRules []Rule
	udpListeners  []*net.UDPConn
	udpRules      []Rule
	connections   map[net.Conn]struct{}
	udpSessions   map[*udpSession]struct{}
	udpByClient   map[string]*udpSession
	closed        bool
	closeOnce     sync.Once
}

const udpSessionTimeout = 2 * time.Minute

type udpSession struct {
	server     *Server
	listener   *net.UDPConn
	clientAddr *net.UDPAddr
	target     *net.UDPConn
	rule       Rule
}

// NewServer creates a forwarding server. Each rule is exposed on both IPv6 and
// IPv4, using the same port for TCP and UDP.
func NewServer(rules []Rule, logger *log.Logger) *Server {
	if logger == nil {
		logger = log.Default()
	}
	return &Server{
		rules:       append([]Rule(nil), rules...),
		logger:      logger,
		dialTimeout: 10 * time.Second,
		connections: make(map[net.Conn]struct{}),
		udpSessions: make(map[*udpSession]struct{}),
		udpByClient: make(map[string]*udpSession),
	}
}

// Run starts all rules and blocks until ctx is cancelled or a listener fails.
// If one listener cannot start, all listeners started by this server are
// closed and the error is returned.
func (s *Server) Run(ctx context.Context) error {
	if len(s.rules) == 0 {
		return errors.New("no forwarding rules configured")
	}

	for _, rule := range s.rules {
		if rule.ListenAddr == "" {
			return fmt.Errorf("rule %q has an empty listen address", rule.Name)
		}
		if rule.TargetAddr == "" {
			return fmt.Errorf("rule %q has an empty target address", rule.Name)
		}

		_, portText, err := net.SplitHostPort(rule.ListenAddr)
		if err != nil {
			s.Close()
			return fmt.Errorf("parse listen address for rule %q: %w", rule.Name, err)
		}
		requestedPort, err := strconv.Atoi(portText)
		if err != nil || requestedPort < 0 || requestedPort > 65535 {
			s.Close()
			return fmt.Errorf("invalid listen port %q for rule %q", portText, rule.Name)
		}

		listener, err := net.Listen("tcp6", rule.ListenAddr)
		if err != nil {
			s.Close()
			return fmt.Errorf("listen for rule %q on %s: %w", rule.Name, rule.ListenAddr, err)
		}
		s.mu.Lock()
		s.listeners = append(s.listeners, listener)
		s.listenerRules = append(s.listenerRules, rule)
		s.mu.Unlock()

		actualPort := listener.Addr().(*net.TCPAddr).Port
		ipv4Listener, err := net.Listen("tcp4", net.JoinHostPort("0.0.0.0", strconv.Itoa(actualPort)))
		if err != nil {
			s.Close()
			return fmt.Errorf("listen IPv4 for rule %q on port %d: %w", rule.Name, actualPort, err)
		}
		s.mu.Lock()
		s.listeners = append(s.listeners, ipv4Listener)
		s.listenerRules = append(s.listenerRules, rule)
		s.mu.Unlock()
		s.logger.Printf("rule %s listening TCP on %s and %s -> %s", rule.Name, listener.Addr(), ipv4Listener.Addr(), rule.TargetAddr)

		udpPort := actualPort
		if requestedPort != 0 {
			udpPort = requestedPort
		}
		udpHost, _, _ := net.SplitHostPort(rule.ListenAddr)
		udpIP := net.ParseIP(udpHost)
		udpAddr := &net.UDPAddr{IP: udpIP, Port: udpPort}
		udpListener, err := net.ListenUDP("udp6", udpAddr)
		if err != nil {
			s.Close()
			return fmt.Errorf("listen IPv6 UDP for rule %q on %s: %w", rule.Name, rule.ListenAddr, err)
		}
		ipv4UDPListener, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: udpPort})
		if err != nil {
			_ = udpListener.Close()
			s.Close()
			return fmt.Errorf("listen UDP for rule %q on %s: %w", rule.Name, rule.ListenAddr, err)
		}
		s.mu.Lock()
		s.udpListeners = append(s.udpListeners, udpListener)
		s.udpRules = append(s.udpRules, rule)
		s.udpListeners = append(s.udpListeners, ipv4UDPListener)
		s.udpRules = append(s.udpRules, rule)
		s.mu.Unlock()
		s.logger.Printf("rule %s listening UDP on %s and %s -> %s", rule.Name, udpListener.LocalAddr(), ipv4UDPListener.LocalAddr(), rule.TargetAddr)
	}

	listenerErrors := make(chan error, len(s.listeners)+len(s.udpListeners))
	var listenersWG sync.WaitGroup
	for i, listener := range s.listeners {
		rule := s.listenerRules[i]
		listenersWG.Add(1)
		go func() {
			defer listenersWG.Done()
			s.acceptLoop(listener, rule, listenerErrors)
		}()
	}
	for i, udpListener := range s.udpListeners {
		rule := s.udpRules[i]
		listenersWG.Add(1)
		go func() {
			defer listenersWG.Done()
			s.udpLoop(udpListener, rule, listenerErrors)
		}()
	}

	var runErr error
	select {
	case <-ctx.Done():
		runErr = nil
	case err := <-listenerErrors:
		runErr = err
	}

	s.Close()
	listenersWG.Wait()
	s.mu.Lock()
	connections := make([]net.Conn, 0, len(s.connections))
	for connection := range s.connections {
		connections = append(connections, connection)
	}
	s.mu.Unlock()
	for _, connection := range connections {
		_ = connection.Close()
	}

	return runErr
}

func (s *Server) acceptLoop(listener net.Listener, rule Rule, listenerErrors chan<- error) {
	for {
		connection, err := listener.Accept()
		if err != nil {
			if s.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			listenerErrors <- fmt.Errorf("accept for rule %q: %w", rule.Name, err)
			return
		}

		s.track(connection)
		go s.handleConnection(connection, rule)
	}
}

func (s *Server) udpLoop(listener *net.UDPConn, rule Rule, listenerErrors chan<- error) {
	buffer := make([]byte, 64*1024)
	for {
		n, clientAddr, err := listener.ReadFromUDP(buffer)
		if err != nil {
			if s.isClosed() || errors.Is(err, net.ErrClosed) {
				return
			}
			listenerErrors <- fmt.Errorf("read UDP for rule %q: %w", rule.Name, err)
			return
		}

		session, err := s.getUDPSession(listener, clientAddr, rule)
		if err != nil {
			s.logger.Printf("rule %s: create UDP upstream %s: %v", rule.Name, rule.TargetAddr, err)
			continue
		}
		if _, err := session.target.Write(buffer[:n]); err != nil {
			s.logger.Printf("rule %s: write UDP to %s: %v", rule.Name, rule.TargetAddr, err)
			s.removeUDPSession(session)
		}
	}
}

func (s *Server) getUDPSession(listener *net.UDPConn, clientAddr *net.UDPAddr, rule Rule) (*udpSession, error) {
	key := rule.Name + "\x00" + clientAddr.String()
	s.mu.Lock()
	if session := s.udpByClient[key]; session != nil {
		s.mu.Unlock()
		return session, nil
	}
	if s.closed {
		s.mu.Unlock()
		return nil, net.ErrClosed
	}
	s.mu.Unlock()

	targetAddr, err := net.ResolveUDPAddr("udp4", rule.TargetAddr)
	if err != nil {
		return nil, err
	}
	target, err := net.DialUDP("udp4", nil, targetAddr)
	if err != nil {
		return nil, err
	}
	session := &udpSession{
		server:     s,
		listener:   listener,
		clientAddr: clientAddr,
		target:     target,
		rule:       rule,
	}

	s.mu.Lock()
	if existing := s.udpByClient[key]; existing != nil {
		s.mu.Unlock()
		_ = target.Close()
		return existing, nil
	}
	if s.closed {
		s.mu.Unlock()
		_ = target.Close()
		return nil, net.ErrClosed
	}
	s.udpByClient[key] = session
	s.udpSessions[session] = struct{}{}
	s.mu.Unlock()

	s.logger.Printf("rule %s: UDP %s -> %s", rule.Name, clientAddr, rule.TargetAddr)
	go s.readUDPSession(session)
	return session, nil
}

func (s *Server) readUDPSession(session *udpSession) {
	defer s.removeUDPSession(session)
	buffer := make([]byte, 64*1024)
	for {
		_ = session.target.SetReadDeadline(time.Now().Add(udpSessionTimeout))
		n, err := session.target.Read(buffer)
		if err != nil {
			return
		}
		if _, err := session.listener.WriteToUDP(buffer[:n], session.clientAddr); err != nil {
			return
		}
	}
}

func (s *Server) removeUDPSession(session *udpSession) {
	_ = session.target.Close()
	s.mu.Lock()
	delete(s.udpSessions, session)
	for key, current := range s.udpByClient {
		if current == session {
			delete(s.udpByClient, key)
		}
	}
	s.mu.Unlock()
}

func (s *Server) handleConnection(client net.Conn, rule Rule) {
	defer s.untrack(client)
	defer client.Close()

	upstream, err := net.DialTimeout("tcp", rule.TargetAddr, s.dialTimeout)
	if err != nil {
		s.logger.Printf("rule %s: connect %s: %v", rule.Name, rule.TargetAddr, err)
		return
	}
	s.track(upstream)
	defer s.untrack(upstream)
	defer upstream.Close()

	s.logger.Printf("rule %s: %s -> %s", rule.Name, client.RemoteAddr(), rule.TargetAddr)
	copyBidirectional(client, upstream)
}

// copyBidirectional keeps both directions alive independently and propagates
// half-close where the underlying connection supports it.
func copyBidirectional(left, right net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)

	copyOne := func(dst, src net.Conn) {
		defer wg.Done()
		_, _ = io.Copy(dst, src)
		if tcpConn, ok := dst.(*net.TCPConn); ok {
			_ = tcpConn.CloseWrite()
		}
	}
	go copyOne(right, left)
	go copyOne(left, right)
	wg.Wait()
}

func (s *Server) track(connection net.Conn) {
	s.mu.Lock()
	if s.closed {
		_ = connection.Close()
	} else {
		s.connections[connection] = struct{}{}
	}
	s.mu.Unlock()
}

func (s *Server) untrack(connection net.Conn) {
	s.mu.Lock()
	delete(s.connections, connection)
	s.mu.Unlock()
}

func (s *Server) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Close stops accepting new connections and closes active connections.
func (s *Server) Close() {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		listeners := append([]net.Listener(nil), s.listeners...)
		udpListeners := append([]*net.UDPConn(nil), s.udpListeners...)
		connections := make([]net.Conn, 0, len(s.connections))
		for connection := range s.connections {
			connections = append(connections, connection)
		}
		udpSessions := make([]*udpSession, 0, len(s.udpSessions))
		for session := range s.udpSessions {
			udpSessions = append(udpSessions, session)
		}
		s.mu.Unlock()

		for _, listener := range listeners {
			_ = listener.Close()
		}
		for _, listener := range udpListeners {
			_ = listener.Close()
		}
		for _, connection := range connections {
			_ = connection.Close()
		}
		for _, session := range udpSessions {
			_ = session.target.Close()
		}
	})
}
