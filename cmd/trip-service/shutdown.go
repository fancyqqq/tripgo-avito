package main

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

func shutdown(ctx context.Context, servers []networkServer, scanner, workers backgroundWorker, closeResources func(), consumers ...backgroundWorker) error {
	serverErr := shutdownServers(ctx, servers)
	var consumerErr error
	for _, consumer := range consumers {
		if err := consumer.Shutdown(ctx); err != nil {
			consumerErr = errors.Join(consumerErr, fmt.Errorf("shutdown consumer: %w", err))
		}
		consumer.Close()
	}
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
	return errors.Join(serverErr, consumerErr, scannerErr, workersErr)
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
