package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

func shutdown(ctx context.Context, servers []networkServer, scanner, workers backgroundWorker, closeResources func(), consumers ...backgroundWorker) error {
	results := make([]error, len(consumers)+1)
	var joined sync.WaitGroup
	joined.Go(func() { results[0] = shutdownServers(ctx, servers) })
	for i, consumer := range consumers {
		joined.Go(func() {
			if err := consumer.Shutdown(ctx); err != nil {
				results[i+1] = fmt.Errorf("shutdown consumer: %w", err)
			}
			consumer.Close()
		})
	}
	joined.Wait()
	serverErr := errors.Join(results...)
	var scannerErr, workersErr error
	if err := scanner.Shutdown(ctx); err != nil {
		scannerErr = fmt.Errorf("shutdown position scanner: %w", err)
	}
	scanner.Close()
	if err := workers.Shutdown(ctx); err != nil {
		workersErr = fmt.Errorf("shutdown position workers: %w", err)
	}
	workers.Close()
	closeResources()
	return errors.Join(serverErr, scannerErr, workersErr)
}

func shutdownServers(ctx context.Context, servers []networkServer) error {
	results := make([]error, len(servers))
	var joined sync.WaitGroup
	for i, server := range servers {
		joined.Go(func() {
			if err := server.Shutdown(ctx); err != nil {
				results[i] = fmt.Errorf("shutdown server: %w", err)
				if closer, ok := server.(httpServer); ok {
					if err := closer.Close(); err != nil {
						results[i] = errors.Join(results[i], fmt.Errorf("force close server: %w", err))
					}
				}
			}
		})
	}
	joined.Wait()
	return errors.Join(results...)
}
