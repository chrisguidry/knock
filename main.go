// knock checks, from outside, that each web host answers and that its
// authentication gate is still closed. It runs the HTTP requests that
// Knock resources declare and exports the results to Prometheus.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

// version is the release this binary was built from. The Dockerfile
// sets it with -ldflags "-X main.version=...". A build without the
// flag, such as go test, reports dev.
var version = "dev"

// defaultProbeConcurrency is how many requests run at once unless
// PROBE_CONCURRENCY says otherwise. Each one holds a connection for at
// most the probe timeout, so this many run several hundred requests
// well inside the default interval.
const defaultProbeConcurrency = 16

// settings is knock's configuration, from its environment.
type settings struct {
	// namespace holds the Lease that the replicas elect a leader with.
	namespace        string
	metricsPort      int
	probeConcurrency int
}

// readSettings reads the configuration with getenv, which is
// os.Getenv outside of tests.
func readSettings(getenv func(string) string) (settings, error) {
	config := settings{
		namespace:        getenv("OPERATOR_NAMESPACE"),
		metricsPort:      9200,
		probeConcurrency: defaultProbeConcurrency,
	}
	if config.namespace == "" {
		return config, errors.New("OPERATOR_NAMESPACE is unset; it names the namespace of the leader election Lease")
	}
	if port := getenv("METRICS_PORT"); port != "" {
		number, err := strconv.Atoi(port)
		if err != nil || number < 1 || number > 65535 {
			return config, fmt.Errorf("METRICS_PORT is %q; it must be a port number from 1 to 65535", port)
		}
		config.metricsPort = number
	}
	if concurrency := getenv("PROBE_CONCURRENCY"); concurrency != "" {
		number, err := strconv.Atoi(concurrency)
		if err != nil || number < 1 {
			return config, fmt.Errorf("PROBE_CONCURRENCY is %q; it must be a whole number of at least 1", concurrency)
		}
		config.probeConcurrency = number
	}
	return config, nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	config, err := readSettings(os.Getenv)
	if err != nil {
		return err
	}
	client, err := inClusterKubeClient()
	if err != nil {
		return err
	}
	// The kubelet stops a pod with SIGTERM, and the context ends on it.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	readings := newMetrics(version)
	address, err := readings.serve(ctx, fmt.Sprintf(":%d", config.metricsPort))
	if err != nil {
		return fmt.Errorf("serving metrics: %w", err)
	}
	fmt.Fprintf(os.Stderr, "knock %s started, metrics on %s\n", version, address)
	return operate(ctx, config, client, readings)
}

// operate runs the reconcile loop while this replica leads, with a new
// controller for each term, until ctx ends.
func operate(ctx context.Context, config settings, client *kubeClient, readings *metrics) error {
	return newElection(client, config.namespace, candidateIdentity(), readings, os.Stderr).serve(ctx, func(ctx context.Context) error {
		return newController(config, client, readings, time.Now, os.Stderr).run(ctx)
	})
}
