package proxy

import (
	"context"
	"io"
	"log"
	"net"
	"strings"
	"testing"
	"time"
)

func TestServerForwardsIPv6TCP(t *testing.T) {
	target, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen target: %v", err)
	}
	defer target.Close()

	targetDone := make(chan error, 1)
	go func() {
		connection, acceptErr := target.Accept()
		if acceptErr != nil {
			targetDone <- acceptErr
			return
		}
		defer connection.Close()
		payload, readErr := io.ReadAll(connection)
		if readErr != nil {
			targetDone <- readErr
			return
		}
		_, writeErr := connection.Write([]byte("reply:" + string(payload)))
		targetDone <- writeErr
	}()

	probe, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 is unavailable: %v", err)
	}
	listenAddr := probe.Addr().String()
	_ = probe.Close()

	server := NewServer([]Rule{{
		Name:       "test",
		ListenAddr: listenAddr,
		TargetAddr: target.Addr().String(),
	}}, log.New(io.Discard, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-serverDone:
		case <-time.After(2 * time.Second):
			t.Fatal("server did not stop")
		}
	}()

	var client net.Conn
	for attempt := 0; attempt < 20; attempt++ {
		client, err = net.DialTimeout("tcp6", listenAddr, 100*time.Millisecond)
		if err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial IPv6 listener: %v", err)
	}

	if _, err := client.Write([]byte("hello")); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	if err := client.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatalf("close client write side: %v", err)
	}
	response, err := io.ReadAll(client)
	_ = client.Close()
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if got, want := string(response), "reply:hello"; got != want {
		t.Fatalf("response = %q, want %q", got, want)
	}

	_, port, err := net.SplitHostPort(listenAddr)
	if err != nil {
		t.Fatalf("split listener address: %v", err)
	}
	ipv4Client, err := net.DialTimeout("tcp4", net.JoinHostPort("127.0.0.1", port), time.Second)
	if err != nil {
		t.Fatalf("dial IPv4 listener: %v", err)
	}
	_ = ipv4Client.Close()

	select {
	case err := <-targetDone:
		if err != nil {
			t.Fatalf("target server: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("target server did not finish")
	}
}

func TestCopyBidirectionalWithPipe(t *testing.T) {
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()

	done := make(chan struct{})
	go func() {
		copyBidirectional(left, right)
		close(done)
	}()

	go func() { _, _ = left.Write([]byte("pipe")) }()
	buffer := make([]byte, 4)
	if _, err := io.ReadFull(right, buffer); err != nil {
		t.Fatalf("read forwarded data: %v", err)
	}
	if !strings.EqualFold(string(buffer), "pipe") {
		t.Fatalf("data = %q, want %q", buffer, "pipe")
	}
	left.Close()
	right.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("bidirectional copy did not stop")
	}
}

func TestServerForwardsIPv6UDP(t *testing.T) {
	target, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP("127.0.0.1").To4(), Port: 0})
	if err != nil {
		t.Fatalf("listen UDP target: %v", err)
	}
	defer target.Close()

	targetDone := make(chan error, 1)
	go func() {
		buffer := make([]byte, 64*1024)
		n, clientAddr, readErr := target.ReadFromUDP(buffer)
		if readErr != nil {
			targetDone <- readErr
			return
		}
		_, writeErr := target.WriteToUDP([]byte("reply:"+string(buffer[:n])), clientAddr)
		targetDone <- writeErr
	}()

	probe, err := net.ListenUDP("udp6", &net.UDPAddr{IP: net.ParseIP("::1"), Port: 0})
	if err != nil {
		t.Skipf("IPv6 UDP is unavailable: %v", err)
	}
	listenAddr := probe.LocalAddr().String()
	_ = probe.Close()

	server := NewServer([]Rule{{
		Name:       "udp-test",
		ListenAddr: listenAddr,
		TargetAddr: target.LocalAddr().String(),
	}}, log.New(io.Discard, "", 0))
	ctx, cancel := context.WithCancel(context.Background())
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Run(ctx) }()
	defer func() {
		cancel()
		select {
		case <-serverDone:
		case <-time.After(2 * time.Second):
			t.Fatal("UDP server did not stop")
		}
	}()

	proxyAddr, err := net.ResolveUDPAddr("udp6", listenAddr)
	if err != nil {
		t.Fatalf("resolve proxy address: %v", err)
	}
	client, err := net.DialUDP("udp6", nil, proxyAddr)
	if err != nil {
		t.Fatalf("dial UDP proxy: %v", err)
	}
	defer client.Close()

	var response []byte
	for attempt := 0; attempt < 20; attempt++ {
		if _, err := client.Write([]byte("hello")); err != nil {
			t.Fatalf("write UDP payload: %v", err)
		}
		_ = client.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		buffer := make([]byte, 64*1024)
		n, _, readErr := client.ReadFromUDP(buffer)
		if readErr == nil {
			response = append([]byte(nil), buffer[:n]...)
			break
		}
	}
	if got, want := string(response), "reply:hello"; got != want {
		t.Fatalf("response = %q, want %q", got, want)
	}

	select {
	case err := <-targetDone:
		if err != nil {
			t.Fatalf("UDP target server: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("UDP target server did not finish")
	}
}
