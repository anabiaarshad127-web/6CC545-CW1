package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"sync"

	filesv1 "example.edu/6cc545/cw1/api/files/v1"
	"example.edu/6cc545/cw1/internal/config"
	"example.edu/6cc545/cw1/internal/httpapi"
	"example.edu/6cc545/cw1/internal/ipc"
	"example.edu/6cc545/cw1/internal/model"
	"example.edu/6cc545/cw1/internal/rpcfiles"
	"example.edu/6cc545/cw1/internal/state"
	"google.golang.org/grpc"
)

const maxSeedSize = 1 << 20

func CheckStage(c config.Config) error {
	return nil
}

func Wire(ctx context.Context, c config.Config, mux *http.ServeMux) (func(), error) {
	status := state.NewStatus()
	mux.HandleFunc("/v1/status", httpapi.StatusResource(status))

	peers := state.NewRegistryWith(c.AddressRule())
	catalog := state.NewCatalog()

	if c.Seed != "" {
		data, err := readSeed(c.Seed)
		if err != nil {
			return nil, err
		}

		var files []model.FileMetadata
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()

		if err := decoder.Decode(&files); err != nil {
			return nil, fmt.Errorf("decode seed file %q: %w", c.Seed, err)
		}

		var extra any
		if err := decoder.Decode(&extra); err != io.EOF {
			if err == nil {
				return nil, fmt.Errorf("seed file %q must contain one JSON value", c.Seed)
			}
			return nil, fmt.Errorf("read end of seed file %q: %w", c.Seed, err)
		}

		if err := catalog.Replace(files); err != nil {
			return nil, fmt.Errorf("validate seed file %q: %w", c.Seed, err)
		}
	}

	mux.HandleFunc("/v1/peers", httpapi.Peers(peers))
	mux.HandleFunc("/v1/remote-files", httpapi.RemoteFiles(peers, c.ID, c.Timeout))

	// Week 6: one bus per node, shared by every publisher and consumer.
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil)).With("node", c.ID)
	hub, err := newEventHub(c.ID, c.EventBuffer, logger)
	if err != nil {
		return nil, err
	}
	mux.HandleFunc("/v1/events", hub.handler())

	// Week 7: with -data the store is the single owner of file content and
	// the catalogue is rebuilt from it. Without -data the CW1 metadata-only
	// catalogue and the Week 6 registration route remain.
	if c.Storage() {
		files, err := newFileService(c.Data, c.MaxFileBytes, catalog, hub)
		if err != nil {
			hub.close()
			return nil, err
		}
		// Week 8: rebuild committed metadata before the node reports ready.
		if err := files.store.Recover(ctx); err != nil {
			hub.close()
			return nil, fmt.Errorf("recover storage: %w", err)
		}
		if err := files.refreshCatalog(); err != nil {
			hub.close()
			return nil, err
		}
		mux.HandleFunc("/v1/files", listOnly(catalog))
		mux.HandleFunc("/v1/files/{name}", files.handle)
	} else {
		mux.HandleFunc("/v1/files", filesWithRegistration(catalog, hub))
	}

	serviceCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	var closers []io.Closer
	var grpcServers []*grpc.Server
	var once sync.Once

	if err := hub.start(&wg); err != nil {
		cancel()
		hub.close()
		return nil, err
	}

	inbox := state.NewInbox()
	// record is the CW1 inbox adapter. A Week 6 peer notification arriving on
	// the same TCP transport goes to the event hub instead of the inbox.
	record := func(m ipc.Message) {
		if e, ok := decodeNotice(m.Text); ok {
			hub.inbound(e)
			return
		}
		inbox.Record(m)
	}
	if len(c.Notify) > 0 {
		hub.forward(serviceCtx, &wg, notifyOverTCP(c.ID, c.Notify, c.Timeout))
	}
	// Week 8: contact each gRPC seed with bounded retries; a seed that
	// answers is registered under the node ID it reports.
	for _, seed := range c.PeerSeeds {
		wg.Add(1)
		go func(seed string) {
			defer wg.Done()
			discoverSeed(serviceCtx, c, seed, peers, hub, logger)
		}(seed)
	}

	mux.HandleFunc("/v1/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			httpapi.ErrorJSON(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		httpapi.WriteJSON(w, http.StatusOK, inbox.Snapshot())
	})

	cleanup := func() {
		once.Do(func() {
			cancel()
			for _, server := range grpcServers {
				server.Stop()
			}
			for _, closer := range closers {
				_ = closer.Close()
			}
			hub.close() // consumers see their channels close and return
			wg.Wait()
		})
	}

	if c.TCP != "" {
		listener, err := net.Listen("tcp", c.TCP)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("listen on TCP %s: %w", c.TCP, err)
		}

		closers = append(closers, listener)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ipc.ServeTCP(serviceCtx, listener, c.ID, c.Timeout, record); err != nil && serviceCtx.Err() == nil {
				log.Printf("TCP service stopped: %v", err)
			}
		}()
	}

	if c.UDP != "" {
		address, err := net.ResolveUDPAddr("udp", c.UDP)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("resolve UDP address %s: %w", c.UDP, err)
		}

		conn, err := net.ListenUDP("udp", address)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("listen on UDP %s: %w", c.UDP, err)
		}

		closers = append(closers, conn)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ipc.ServeUDP(serviceCtx, conn, c.ID, c.Timeout, inbox.Record); err != nil && serviceCtx.Err() == nil {
				log.Printf("UDP service stopped: %v", err)
			}
		}()
	}

	if c.GRPC != "" {
		listener, err := net.Listen("tcp", c.GRPC)
		if err != nil {
			cleanup()
			return nil, fmt.Errorf("listen on gRPC %s: %w", c.GRPC, err)
		}

		server := grpc.NewServer(
			grpc.MaxRecvMsgSize(4096),
			grpc.MaxSendMsgSize(65536),
		)
		filesv1.RegisterFileServiceServer(server, &rpcfiles.Service{
			NodeID:  c.ID,
			Catalog: catalog,
		})

		closers = append(closers, listener)
		grpcServers = append(grpcServers, server)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := server.Serve(listener); err != nil && serviceCtx.Err() == nil {
				log.Printf("gRPC service stopped: %v", err)
			}
		}()
	}

	return cleanup, nil
}

func readSeed(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open seed file %q: %w", path, err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxSeedSize+1))
	if err != nil {
		return nil, fmt.Errorf("read seed file %q: %w", path, err)
	}
	if len(data) > maxSeedSize {
		return nil, fmt.Errorf("seed file %q exceeds the 1 MiB limit", path)
	}

	return data, nil
}
