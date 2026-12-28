package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/vrc/nimbus/internal/app"
	"github.com/vrc/nimbus/internal/backup"
	"github.com/vrc/nimbus/internal/config"
	"github.com/vrc/nimbus/internal/dbbackup"
	"github.com/vrc/nimbus/internal/domain"
	httpserver "github.com/vrc/nimbus/internal/http"
	"github.com/vrc/nimbus/internal/s3gw"
	"github.com/vrc/nimbus/internal/store/sqlite"
	"github.com/vrc/nimbus/internal/telegram"
	"github.com/vrc/nimbus/internal/webdavgw"
)

func main() {
	if len(os.Args) > 1 {
		if err := runCommand(os.Args[1:]); err != nil {
			log.Fatalf("%v", err)
		}
		return
	}

	log.Println("nimbus starting…")
	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("config: %v", err)
	}
	var encryptor *app.PartEncryptor
	if len(cfg.EncryptionKey) > 0 {
		encryptor, err = app.NewPartEncryptor(cfg.EncryptionKey)
		if err != nil {
			log.Fatalf("file encryption key: %v", err)
		}
	}

	dbStart := time.Now()
	store, err := sqlite.Open(cfg.DatabaseURL)
	if err != nil {
		log.Fatalf("db: %v", err)
	}
	defer store.Close()
	log.Printf("database ready in %s", time.Since(dbStart).Round(time.Millisecond))
	log.Printf("telegram chunk size: %d bytes (%d MiB), web upload workers: %d", cfg.ChunkSize, cfg.ChunkSize>>20, cfg.UploadWorkers)
	if encryptor != nil {
		log.Println("file encryption: AES-256-GCM enabled for new uploads and backups (existing plaintext data remains readable)")
	} else {
		log.Println("file encryption: disabled (set NIMBUS_ENCRYPTION_KEY to enable AES-256-GCM for new uploads and backups)")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	tg := telegram.New(cfg.TelegramAPIID, cfg.TelegramAPIHash, cfg.DataDir)

	var blobs domain.BlobStore = tg
	storageBackend := "mtproto"
	if cfg.TelegramBotAPIURL != "" {
		blobs = telegram.NewBotAPI(cfg.TelegramBotAPIURL, cfg.TelegramBotToken, cfg.TelegramStorageChatID)
		storageBackend = "bot_api"
		log.Println("storage backend: Telegram Bot API")
	} else {
		log.Println("storage backend: MTProto")
	}

	go func() {
		log.Println("connecting to Telegram…")
		if err := tg.Start(ctx); err != nil {
			log.Printf("telegram: %v (API stays up; sign in again from the web UI)", err)
			return
		}
		if tg.IsConfigured() {
			log.Println("telegram connected")
		} else {
			log.Println("telegram api credentials missing — enter them in the web UI")
		}
	}()

	if cfg.Public {
		log.Println("public mode: Telegram sign-in only (no access key)")
	} else {
		log.Printf("access key required: X-Nimbus-Access (see %s)", filepath.Join(cfg.DataDir, "access.secret"))
	}
	log.Printf("storage API key: X-Nimbus-Key (see %s)", filepath.Join(cfg.DataDir, "api.key"))

	svc := &app.Services{
		Nodes:              store,
		Parts:              store,
		Shares:             store,
		Data:               store,
		Edits:              store,
		BotGrants:          store,
		Passkeys:           store,
		TOTP:               store,
		Social:             store,
		SocialApp:          store,
		Blobs:              blobs,
		StorageBackend:     storageBackend,
		TG:                 tg,
		Messenger:          tg,
		Setup:              tg,
		JWTSecret:          []byte(cfg.JWTSecret),
		JWTTTL:             time.Duration(cfg.JWTTTLHours) * time.Hour,
		ChunkSize:          cfg.ChunkSize,
		DataDir:            cfg.DataDir,
		UploadWorkers:      cfg.UploadWorkers,
		Encryption:         encryptor,
		BackupSecret:       cfg.BackupSecret,
		DBImport:           store,
		Maintenance:        store,
		TrashRetentionDays: cfg.TrashRetentionDays,
	}
	backupSvc := backup.NewService(cfg.DataDir, store, svc, store, encryptor)
	svc.Backup = backupSvc
	// IP guard: new client IPs are reported to the owner's Telegram.
	// Destination and bot config live in the DB (Settings → Security);
	// env is only the initial fallback seed. Default with nothing
	// configured: the Nimbus Storage channel.
	persisted, persistedErr := store.GetIPGuardSettings(ctx)
	dbBotConfigured := persistedErr == nil && persisted.AlertBotToken != "" && persisted.AlertBotChatID != ""
	defaultDest := defaultIPAlertDest(cfg, dbBotConfigured)
	ipNotify, ipNotifyChannel := ipGuardNotifier(cfg, tg, func() (string, int64) {
		if svc.IPGuard == nil {
			return defaultDest, 0
		}
		return svc.IPGuard.CurrentAlertDest(), svc.IPGuard.CurrentAlertChatID()
	}, func() (string, string, string, bool) {
		if svc.IPGuard == nil {
			return "", "", "", false
		}
		return svc.IPGuard.CurrentBotConfig()
	})
	svc.IPGuard = app.NewIPGuard(store, app.IPGuardMode(cfg.IPGuardMode), cfg.IPAllowlist, cfg.IPBlocklist, ipNotify, ipNotifyChannel, cfg.TrustedProxies, defaultDest)
	svc.IPGuard.SetEnvBotConfig(cfg.IPAlertBotToken, cfg.IPAlertChatID, cfg.IPAlertBotAPIURL)
	// UI-saved settings (Settings → Security) override the env defaults and
	// survive restarts; env values remain the fallback/reset target.
	if persistedErr == nil {
		svc.IPGuard.ApplyPersistedSettings(svc.DecryptedIPGuardSettings(persisted))
		log.Printf("ip guard: applied settings saved from the ui (mode=%q alert_dest=%q trusted_set=%v)", persisted.Mode, persisted.AlertDest, persisted.TrustedSet)
	} else if !errors.Is(persistedErr, domain.ErrNotFound) {
		log.Printf("ip guard: loading ui settings failed: %v (using environment defaults)", persistedErr)
	}
	log.Printf("ip guard: telegram alerts via %s (destination changeable in Settings > Security)", svc.IPGuard.CurrentAlertChannelLabel())
	// IP geolocation/ASN from the free ip2geo (DB-IP Lite) databases:
	// load what's on disk now, download/refresh monthly in the background.
	if cfg.IP2GeoOff {
		log.Println("ip2geo: disabled (NIMBUS_IP2GEO_OFF=true)")
	} else {
		geoDir := cfg.IP2GeoDir
		if geoDir == "" {
			geoDir = filepath.Join(cfg.DataDir, "ip2geo")
		}
		geoSvc := app.NewIPGeoService(geoDir, cfg.IP2GeoCityURL, cfg.IP2GeoASNURL)
		if err := geoSvc.LoadExisting(); err != nil {
			log.Printf("ip2geo: %v (downloading in background)", err)
		}
		svc.IPGuard.GeoLookup = geoSvc.Lookup
		svc.IPGuard.GeoReady = geoSvc.Ready
		geoSvc.OnRefresh = func() {
			if n, err := svc.BackfillIPGuardGeo(ctx); err == nil && n > 0 {
				log.Printf("ip2geo: backfilled location/asn for %d existing ip entries", n)
			} else if err != nil {
				log.Printf("ip2geo: backfill failed: %v", err)
			}
		}
		if geoSvc.Ready() {
			if n, err := svc.BackfillIPGuardGeo(ctx); err == nil && n > 0 {
				log.Printf("ip2geo: backfilled location/asn for %d existing ip entries", n)
			} else if err != nil {
				log.Printf("ip2geo: backfill failed: %v", err)
			}
		}
		geoSvc.RefreshAsync(ctx)
	}
	switch svc.IPGuard.CurrentMode() {
	case app.IPGuardOff:
		log.Println("ip guard disabled (changeable anytime in Settings > Security)")
	case app.IPGuardEnforce:
		log.Printf("ip guard ENFORCE: only whitelisted ips may use the api; new ips are reported via %s", svc.IPGuard.CurrentAlertChannelLabel())
	default:
		log.Printf("ip guard monitor: new ips are reported via %s and allowed until you block them in Settings > Security", svc.IPGuard.CurrentAlertChannelLabel())
	}
	if len(cfg.IPAllowlist) > 0 || len(cfg.IPBlocklist) > 0 {
		log.Printf("ip guard env lists: allow=%v block=%v", cfg.IPAllowlist, cfg.IPBlocklist)
	}
	if trusted := svc.IPGuard.CurrentTrustedProxies(); trusted != nil {
		log.Printf("trusted proxies (forwarding headers honored only from these): %v", trusted)
	} else {
		log.Println("trusted proxies: defaults (loopback + private ranges); change in Settings > Security or set NIMBUS_TRUSTED_PROXIES")
	}
	if cfg.DBBackupEnabled {
		svc.DBBackup = dbbackup.NewService(cfg.DataDir, store, blobs, cfg.DBBackupPrefix, cfg.DBBackupKeep, encryptor)
		if encryptor != nil {
			log.Printf("telegram database backup enabled (prefix %s, keep %d, AES-256-GCM encryption on)", cfg.DBBackupPrefix, cfg.DBBackupKeep)
		} else {
			log.Printf("telegram database backup enabled (prefix %s, keep %d, plaintext: NIMBUS_ENCRYPTION_KEY is not set)", cfg.DBBackupPrefix, cfg.DBBackupKeep)
		}
		if cfg.DBBackupHours > 0 {
			log.Printf("automatic database backup enabled (every %dh)", cfg.DBBackupHours)
			go runAutoDBBackup(ctx, svc.DBBackup, time.Duration(cfg.DBBackupHours)*time.Hour)
		} else {
			log.Println("automatic database backup disabled (NIMBUS_DB_BACKUP_INTERVAL_HOURS=0)")
		}
	}
	retentionEnabled := cfg.TrashRetentionEnabled && cfg.DBBackupEnabled
	if retentionEnabled {
		log.Printf("trash retention enabled (%d days, runs every %dh; Telegram files are kept)", cfg.TrashRetentionDays, cfg.TrashRetentionHours)
	} else if cfg.TrashRetentionEnabled {
		log.Println("trash retention disabled: NIMBUS_DB_BACKUP_ENABLED=false (a restorable snapshot is required)")
	} else {
		log.Println("trash retention disabled")
	}
	svc.ConfigureSocialOAuth(app.SocialOAuthConfig{
		PublicBaseURL:   cfg.PublicBaseURL,
		TikTokClientKey: cfg.TikTokClientKey,
		TikTokSecret:    cfg.TikTokSecret,
		MetaAppID:       cfg.MetaAppID,
		MetaAppSecret:   cfg.MetaAppSecret,
	})
	if _, err := store.EnsureRoot(ctx); err != nil {
		log.Fatalf("root: %v", err)
	}
	if retentionEnabled {
		go runTrashRetention(ctx, svc, cfg.TrashRetentionDays, time.Duration(cfg.TrashRetentionHours)*time.Hour)
	}

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpserver.New(svc, cfg.CORSOrigins, cfg.AccessSecret, cfg.APIKey, cfg.Public, cfg.WebDir, cfg.S3Port, cfg.TrustedProxies).Router(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Minute,
		WriteTimeout:      2 * time.Hour, // long media downloads; still bounded
		IdleTimeout:       2 * time.Minute,
	}

	var s3srv *http.Server
	s3cfg, err := s3gw.Load(cfg.DataDir, cfg.S3Enabled, cfg.S3Region)
	if err != nil {
		log.Fatalf("s3 gateway: %v", err)
	}
	if s3cfg.Enabled {
		s3srv = &http.Server{
			Addr:              ":" + cfg.S3Port,
			Handler:           s3gw.New(svc, s3cfg, cfg.DataDir).Handler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Minute,
			WriteTimeout:      2 * time.Hour,
			IdleTimeout:       2 * time.Minute,
		}
		go func() {
			log.Printf("s3 gateway listening on http://localhost:%s (region %s, access key %s)", cfg.S3Port, s3cfg.Region, s3cfg.AccessKey)
			if err := s3srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("s3 gateway: %v", err)
			}
		}()
	} else {
		log.Printf("s3 gateway disabled (NIMBUS_S3_ENABLED=true to enable, access key %s)", s3cfg.AccessKey)
	}

	var webdavSrv *http.Server
	if cfg.WebDAVEnabled {
		dav, err := webdavgw.New(svc, cfg.DataDir)
		if err != nil {
			log.Fatalf("webdav gateway: %v", err)
		}
		webdavSrv = &http.Server{
			Addr:              ":" + cfg.WebDAVPort,
			Handler:           dav.Handler(),
			ReadHeaderTimeout: 10 * time.Second,
			ReadTimeout:       30 * time.Minute,
			WriteTimeout:      2 * time.Hour,
			IdleTimeout:       2 * time.Minute,
		}
		go func() {
			log.Printf("webdav gateway listening on http://localhost:%s (basic auth access key %s)", cfg.WebDAVPort, s3cfg.AccessKey)
			if err := webdavSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Fatalf("webdav gateway: %v", err)
			}
		}()
	} else {
		log.Printf("webdav gateway disabled (NIMBUS_WEBDAV_ENABLED=true to enable, access key %s)", s3cfg.AccessKey)
	}

	go func() {
		log.Printf("nimbus listening on http://localhost:%s", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http: %v", err)
		}
	}()
	go func() {
		if err := store.PrepareSearch(ctx); err != nil && ctx.Err() == nil {
			log.Printf("search index: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	tg.Stop()
	_ = srv.Shutdown(shutdownCtx)
	if s3srv != nil {
		_ = s3srv.Shutdown(shutdownCtx)
	}
	if webdavSrv != nil {
		_ = webdavSrv.Shutdown(shutdownCtx)
	}
	log.Println("nimbus stopped")
}

// defaultIPAlertDest resolves the environment fallback destination:
// NIMBUS_IP_ALERT_DEST, then NIMBUS_IP_ALERT_TO_STORAGE_CHANNEL presence,
// then the bot when configured, otherwise the storage channel.
func defaultIPAlertDest(cfg config.Config, dbBotConfigured bool) string {
	switch cfg.IPAlertDestEnv {
	case app.IPAlertDestStorage, app.IPAlertDestSaved, app.IPAlertDestBot, app.IPAlertDestCustom:
		return cfg.IPAlertDestEnv
	}
	if cfg.IPAlertToStorageChannel != nil {
		if *cfg.IPAlertToStorageChannel {
			return app.IPAlertDestStorage
		}
		return app.IPAlertDestSaved
	}
	if dbBotConfigured || (cfg.IPAlertBotToken != "" && cfg.IPAlertChatID != "") {
		return app.IPAlertDestBot
	}
	return app.IPAlertDestStorage
}

func ipAlertChannelLabel(dest string, chatID int64, botConfigured bool) string {
	switch dest {
	case app.IPAlertDestBot:
		if botConfigured {
			return "telegram bot"
		}
		return "telegram bot (not configured)"
	case app.IPAlertDestCustom:
		if chatID != 0 {
			return "telegram custom group"
		}
		return "telegram custom group (not configured)"
	case app.IPAlertDestSaved:
		return "telegram saved messages"
	default:
		return "telegram storage channel"
	}
}

// ipGuardNotifier builds the Telegram alert sender for new IPs. Alerts are
// plain text (never files), tagged #IPBLOCK. The effective destination is
// read per-alert (UI changeable in Settings → Security): storage channel
// (default; falls back to Saved Messages), Saved Messages, the configured
// alert bot, or any custom group/channel/user by chat ID. All alerts (new
// IP, login, repeated failures, S3 lockout, test) use this one sender, and
// a selected non-storage destination never falls back to storage.
func ipGuardNotifier(cfg config.Config, tg *telegram.Client, currentDest func() (string, int64), currentBot func() (token, chatID, apiURL string, configured bool)) (func(ctx context.Context, text string) error, string) {
	selfSend := func(ctx context.Context, text string) error {
		return tg.SendMessageToSelf(ctx, text)
	}
	storageSend := func(ctx context.Context, text string) error {
		if err := tg.SendMessageToStorageChannel(ctx, text); err != nil {
			log.Printf("ip guard: storage channel alert failed (%v); falling back to saved messages", err)
			return selfSend(ctx, text)
		}
		return nil
	}
	// Bot sender reads the effective config per alert (UI-saved DB values
	// override env without a restart). A configured destination is
	// authoritative: never silently reroute alerts to the storage channel
	// when the selected bot/chat cannot be reached.
	botSend := func(ctx context.Context, text string) error {
		token, chatID, apiURL, ok := "", "", "", false
		if currentBot != nil {
			token, chatID, apiURL, ok = currentBot()
		}
		if !ok {
			return fmt.Errorf("%w: alert destination is bot but bot token/chat ID are not configured", domain.ErrNotConfigured)
		}
		if apiURL == "" {
			apiURL = "https://api.telegram.org"
		}
		bot := telegram.NewBotAPI(apiURL, token, chatID)
		if err := bot.SendMessage(ctx, chatID, text); err != nil {
			log.Printf("ip guard: telegram bot alert failed: %v", err)
			return err
		}
		return nil
	}
	send := func(ctx context.Context, text string) error {
		dest, chatID := app.IPAlertDestStorage, int64(0)
		if currentDest != nil {
			dest, chatID = currentDest()
		}
		switch dest {
		case app.IPAlertDestSaved:
			return selfSend(ctx, text)
		case app.IPAlertDestBot:
			return botSend(ctx, text)
		case app.IPAlertDestCustom:
			if chatID == 0 {
				return fmt.Errorf("%w: alert destination is custom but no chat ID is configured", domain.ErrNotConfigured)
			}
			if err := tg.SendMessageToPeerID(ctx, chatID, text); err != nil {
				log.Printf("ip guard: custom group alert (%d) failed: %v", chatID, err)
				return err
			}
			return nil
		default: // storage (falls back to Saved Messages if the channel fails)
			return storageSend(ctx, text)
		}
	}
	return send, ipAlertChannelLabel(defaultIPAlertDest(cfg, false), 0, cfg.IPAlertBotToken != "" && cfg.IPAlertChatID != "")
}

// runAutoDBBackup uploads a database snapshot after startup when no fresh
// backup exists, then once per interval. Retention snapshots and manual
// backups count too, so restarts do not create duplicate copies.
func runAutoDBBackup(ctx context.Context, svc *dbbackup.Service, every time.Duration) {
	if every <= 0 {
		return
	}
	delay := 2 * time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if wait := nextBackupDelay(svc, every, time.Now()); wait > 0 {
			delay = wait
			continue
		}
		entry, ran, err := svc.RunOnceIfDue(ctx, every)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("automatic database backup: %v (retrying in 30m)", err)
			delay = 30 * time.Minute
			continue
		}
		if !ran {
			// A retention or manual backup finished while we were waiting.
			delay = nextBackupDelay(svc, every, time.Now())
			if delay <= 0 {
				delay = time.Minute
			}
			continue
		}
		log.Printf("automatic database backup: uploaded %s (message %d, %d bytes)", entry.Name, entry.MessageID, entry.Size)
		delay = every
	}
}

// nextBackupDelay returns zero when a backup is due, or the time left until
// the newest indexed backup is older than every.
func nextBackupDelay(svc *dbbackup.Service, every time.Duration, now time.Time) time.Duration {
	entries, err := svc.List()
	if err != nil || len(entries) == 0 {
		return 0
	}
	latest := entries[0].CreatedAt
	for _, entry := range entries[1:] {
		if entry.CreatedAt.After(latest) {
			latest = entry.CreatedAt
		}
	}
	elapsed := now.Sub(latest)
	if elapsed < 0 || elapsed >= every {
		return 0
	}
	return every - elapsed
}

// runTrashRetention waits for Telegram to settle, then runs metadata-only trash
// cleanup once per interval. Failures (for example a missing pre-cleanup
// backup) are retried sooner than the normal interval.
func runTrashRetention(ctx context.Context, svc *app.Services, days int, every time.Duration) {
	delay := time.Minute
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		if _, err := svc.RunTrashRetention(ctx, days); err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("trash retention: %v (retrying in 30m)", err)
			delay = 30 * time.Minute
			continue
		}
		delay = every
	}
}
