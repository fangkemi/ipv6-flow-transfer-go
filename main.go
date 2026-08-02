package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"ipv6-flow-transfer/proxy"
)

func main() {
	var (
		listen0 = flag.String("listen-0", "[::]:8890", "IPv6 listen address for the first forwarder")
		target0 = flag.String("target-0", "127.0.0.1:7890", "local target for the first forwarder")
		listen1 = flag.String("listen-1", "[::]:8891", "IPv6 listen address for the second forwarder")
		target1 = flag.String("target-1", "127.0.0.1:7891", "local target for the second forwarder")
	)
	flag.Parse()

	logger := log.New(os.Stdout, "ipv6-flow-transfer ", log.LstdFlags)
	server := proxy.NewServer([]proxy.Rule{
		{Name: "8890", ListenAddr: *listen0, TargetAddr: *target0},
		{Name: "8891", ListenAddr: *listen1, TargetAddr: *target1},
	}, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Printf("forwarding %s -> %s and %s -> %s", *listen0, *target0, *listen1, *target1)
	if err := server.Run(ctx); err != nil {
		logger.Fatal(err)
	}
	logger.Println("stopped")
}
