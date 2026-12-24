package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/iceking2nd/iptv-proxy/internal/config"
	"github.com/iceking2nd/iptv-proxy/internal/dhcp"
	"github.com/iceking2nd/iptv-proxy/internal/igmp"
	"github.com/iceking2nd/iptv-proxy/internal/logging"
	"github.com/iceking2nd/iptv-proxy/internal/netio"
	"github.com/iceking2nd/iptv-proxy/internal/proxy"
	"github.com/iceking2nd/iptv-proxy/internal/raw"
	"github.com/iceking2nd/iptv-proxy/internal/server"
)

// Run wires together DHCP/static auth, IGMP, stream proxy, and HTTP server.
func Run(ctx context.Context, cfg *config.Config, version string) error {
	log := logging.WithFunc(0)

	authIface := cfg.EffectiveAuthInterface()
	authMAC, err := netio.InterfaceMAC(authIface)
	if err != nil {
		return fmt.Errorf("auth interface %q: %w", authIface, err)
	}
	if cfg.Auth.MAC != "" {
		wantMAC, err := net.ParseMAC(cfg.Auth.MAC)
		if err != nil {
			return fmt.Errorf("auth.mac: %w", err)
		}
		if err := netio.SetInterfaceMAC(authIface, wantMAC); err != nil {
			log.WithError(err).Warn("set auth interface MAC failed, continuing with current MAC")
		} else {
			authMAC = append(net.HardwareAddr(nil), wantMAC...)
		}
	}
	log.WithFields(map[string]any{
		"interface": authIface, "mac": authMAC.String(), "mode": cfg.Auth.Mode,
	}).Info("auth interface ready")

	mcSock, err := raw.OpenSocket(cfg.Multicast.Interface, cfg.Multicast.ReadBufferBytes)
	if err != nil {
		return fmt.Errorf("multicast interface %q: %w", cfg.Multicast.Interface, err)
	}
	mcMAC := mcSock.HardwareAddr()
	sourceMAC := authMAC
	if cfg.Multicast.SourceMAC != "" {
		parsed, err := net.ParseMAC(cfg.Multicast.SourceMAC)
		if err != nil {
			_ = mcSock.Close()
			return fmt.Errorf("multicast.source_mac: %w", err)
		}
		sourceMAC = parsed
	}
	log.WithFields(map[string]any{
		"interface": cfg.Multicast.Interface, "iface_mac": mcMAC.String(), "source_mac": sourceMAC.String(),
	}).Info("multicast interface ready")

	igmpMgr := igmp.NewManager(mcSock, igmp.Config{
		SourceMAC:      sourceMAC,
		ReportInterval: cfg.Multicast.ReportInterval,
		LeaveDelay:     cfg.Multicast.LeaveDelay,
		MaxQueryDelay:  cfg.Multicast.MaxQueryDelay,
		SendLeave:      cfg.Multicast.SendLeave,
	})
	reportIfaces := cfg.ReportInterfaces()
	reportSocks := make([]igmp.FrameSocket, 0, len(reportIfaces))
	var extraReportSocks []*raw.Socket
	for _, iface := range reportIfaces {
		if iface == cfg.Multicast.Interface {
			reportSocks = append(reportSocks, mcSock)
			continue
		}
		sock, err := raw.OpenSocketOptions(iface, raw.Options{
			Protocol:    raw.EthPIPv4,
			Promiscuous: false,
		})
		if err != nil {
			for _, s := range extraReportSocks {
				_ = s.Close()
			}
			_ = mcSock.Close()
			return fmt.Errorf("auth report interface %q: %w", iface, err)
		}
		extraReportSocks = append(extraReportSocks, sock)
		reportSocks = append(reportSocks, sock)
	}
	defer func() {
		for _, s := range extraReportSocks {
			_ = s.Close()
		}
	}()
	igmpMgr.SetReportSockets(reportSocks...)
	log.WithFields(map[string]any{
		"mode": cfg.Multicast.ReportMode, "interfaces": reportIfaces,
	}).Info("IGMP report interfaces configured")
	proxyMgr := proxy.NewManager(igmpMgr, proxy.Config{
		BufferSize: cfg.Multicast.BufferSize,
		MaxClients: cfg.HTTP.MaxClients,
	})
	igmpMgr.SetDatagramHandler(proxyMgr.HandleDatagram)

	var leaseMu sync.RWMutex
	var leaseIP net.IP
	setLeaseIP := func(ip net.IP) {
		leaseMu.Lock()
		if ip == nil {
			leaseIP = nil
		} else if v4 := ip.To4(); v4 != nil {
			leaseIP = append(net.IP(nil), v4...)
		} else {
			leaseIP = nil
		}
		leaseMu.Unlock()
	}
	getLeaseIP := func() net.IP {
		leaseMu.RLock()
		defer leaseMu.RUnlock()
		return append(net.IP(nil), leaseIP...)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	errCh := make(chan error, 4)

	switch cfg.Auth.Mode {
	case "static":
		ip, mask, err := cfg.Auth.StaticAddress()
		if err != nil {
			_ = mcSock.Close()
			return fmt.Errorf("auth static address: %w", err)
		}
		if cfg.Auth.StaticApply {
			if err := netio.ConfigureIPv4Address(authIface, ip, mask); err != nil {
				log.WithError(err).Warn("configure auth interface static address failed, continuing")
			}
		}
		setLeaseIP(ip)
		igmpMgr.SetSourceIP(ip)
		log.WithFields(map[string]any{"ip": ip.String(), "mask": mask.String()}).Info("using static auth IP")
	case "dhcp":
		tr, err := dhcp.NewLinuxTransport(authIface, 68)
		if err != nil {
			_ = mcSock.Close()
			return err
		}
		client, err := dhcp.NewClient(dhcp.Config{
			MAC:           authMAC,
			Hostname:      cfg.Auth.DHCP.Hostname,
			VendorClass:   cfg.Auth.DHCP.VendorClass,
			RetryInterval: cfg.Auth.DHCP.RetryInterval,
			ReleaseOnExit: cfg.Auth.DHCP.ReleaseOnExit,
			OnLease: func(l dhcp.Lease) {
				setLeaseIP(l.IP)
				igmpMgr.SetSourceIP(l.IP)
			},
			OnConfigure: func(ip net.IP, mask net.IPMask) error {
				return netio.ConfigureIPv4Address(authIface, ip, mask)
			},
			OnExpire: func() {
				setLeaseIP(nil)
				if err := netio.ClearIPv4Address(authIface); err != nil {
					logging.WithFunc(0).WithError(err).Debug("clear expired auth interface address failed")
				}
			},
		}, tr)
		if err != nil {
			_ = mcSock.Close()
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := client.Run(runCtx); err != nil {
				select {
				case errCh <- fmt.Errorf("dhcp client: %w", err):
				default:
				}
			}
		}()
	default:
		_ = mcSock.Close()
		return fmt.Errorf("unsupported auth.mode %q", cfg.Auth.Mode)
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := igmpMgr.Run(runCtx); err != nil {
			select {
			case errCh <- fmt.Errorf("igmp manager: %w", err):
			default:
			}
		}
	}()

	httpSrv := server.New(proxyMgr, server.Config{
		ContentType:    cfg.HTTP.ContentType,
		EnableStatus:   cfg.HTTP.EnableStatus,
		Version:        version,
		StatusInterval: cfg.HTTP.StatusInterval,
	}, getLeaseIP)
	ln, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		cancel()
		wg.Wait()
		return fmt.Errorf("listen %s: %w", cfg.HTTP.Listen, err)
	}
	httpServer := &http.Server{
		Handler:           httpSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
		WriteTimeout:      0,
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		log.WithField("listen", ln.Addr().String()).Info("http server listening")
		if err := httpServer.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			select {
			case errCh <- fmt.Errorf("http server: %w", err):
			default:
			}
		}
	}()

	var runErr error
	select {
	case <-ctx.Done():
		log.Info("shutdown signal received")
	case err := <-errCh:
		runErr = err
		log.WithError(err).Error("component failed, shutting down")
	}
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	if err := httpServer.Shutdown(shutdownCtx); err != nil {
		log.WithError(err).Warn("http server shutdown error")
		_ = httpServer.Close()
	}
	wg.Wait()
	log.Info("iptv-proxy stopped")
	return runErr
}
