package vkturn

import (
	"context"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	workersPerGroup  = 9
	defaultCycleSecs = 36000
)

func WorkerGroup(
	ctx context.Context,
	groupID int,
	hashIndex int,
	tp *TurnParams,
	peer *net.UDPAddr,
	d *Dispatcher,
	localPort string,
	getConfig bool,
	configCh chan<- string,
	workerIDs []int,
	pauseFlag *int32,
	deviceID, password string,
	stats *Stats,
	waitCreds <-chan struct{},
	signalCreds chan<- struct{},
	waitSpawn <-chan struct{},
	signalSpawn chan<- struct{},
	failConfig func(error),
) {

	if waitCreds != nil {
		select {
		case <-waitCreds:
		case <-ctx.Done():
			return
		}
	}

	var configSent int32
	if !getConfig {
		configSent = 1
	}

	for atomic.LoadInt32(pauseFlag) != 0 {
		if ctx.Err() != nil {
			return
		}
		time.Sleep(1 * time.Second)
	}

	credStreamID := groupID * 100
	var hash string
	var creds *Credentials
	if own := tp.OwnedTURN; own != nil {
		creds = &Credentials{User: own.Username, Pass: own.Password, TurnURLs: []string{own.Address}}
		log.Printf("[ГРУППА #%d] Использую TURN RustleBoost", groupID)
	} else {
		hashes := []string{tp.Hashes[hashIndex%len(tp.Hashes)]}
		if getConfig {
			hashes = tp.Hashes
		}
		log.Printf("[ГРУППА #%d] Запрос данных TURN", groupID)
		selected, initial, err := getInitialCredentials(ctx, hashes, credStreamID, GetCreds)
		if err != nil {
			log.Printf("[ГРУППА #%d] Ошибка кредов: %v", groupID, err)
			if getConfig {
				failConfig(initialCredentialsError(err))
			}
			return
		}
		creds, hash = initial, hashes[selected]
		if getConfig && selected > 0 {
			// Остальные группы прочитают список после сигнала о получении данных TURN.
			tp.Hashes = hashes[selected:]
			log.Printf("[ГРУППА #%d] Использую резервную ссылку VK (позиция %d)", groupID, selected+1)
		}
	}

	log.Printf("[ГРУППА #%d] Креды OK, TURN: %v, %d воркеров", groupID, creds.TurnURLs, len(workerIDs))

	var configRequestInFlight int32
	var wg sync.WaitGroup
	var credsMu sync.RWMutex
	var refreshMu sync.Mutex
	var lastCredRefresh atomic.Int64

	refreshCreds := func(reason string) bool {
		if tp.OwnedTURN != nil {
			return false
		}
		refreshMu.Lock()
		defer refreshMu.Unlock()

		now := time.Now().Unix()
		last := lastCredRefresh.Load()
		if last > 0 && now-last < 15 {
			log.Printf("[TURN] Креды уже обновлялись %d сек назад, ждём следующий retry (%s)", now-last, reason)
			return true
		}

		getStreamCache(credStreamID).invalidate(credStreamID)
		u, p, urls, refreshErr := GetCreds(ctx, hash, credStreamID)
		if refreshErr != nil {
			log.Printf("[TURN] Не удалось обновить креды после %s: %v", reason, refreshErr)
			return false
		}

		credsMu.Lock()
		creds = &Credentials{User: u, Pass: p, TurnURLs: urls, CacheStreamID: credStreamID}
		credsMu.Unlock()
		lastCredRefresh.Store(time.Now().Unix())
		log.Printf("[TURN] Креды обновлены после %s, TURN urls=%d", reason, len(urls))
		return true
	}

	if signalCreds != nil {
		go func() {
			time.Sleep(2 * time.Second)
			close(signalCreds)
		}()
	}

	if waitSpawn != nil {
		select {
		case <-waitSpawn:
		case <-ctx.Done():
			return
		}
	}

	for _, wid := range workerIDs {
		wg.Add(1)

		go func(wid int) {
			defer wg.Done()

			shouldGetConfig := getConfig
			attempt := 0

			for {
				if ctx.Err() != nil {
					return
				}

				getConf := false
				if shouldGetConfig && atomic.LoadInt32(&configSent) == 0 {
					getConf = atomic.CompareAndSwapInt32(&configRequestInFlight, 0, 1)
				}
				var cc chan<- string
				if getConf {
					cc = configCh
				}

				credsMu.RLock()
				credsSnapshot := *creds
				credsSnapshot.TurnURLs = cloneStringSlice(creds.TurnURLs)
				credsMu.RUnlock()

				configDelivered, sessErr := RunSession(ctx, tp, peer, d, localPort,
					getConf, cc, wid, attempt, &credsSnapshot, deviceID, password, stats)

				if getConf {
					if configDelivered {
						atomic.StoreInt32(&configSent, 1)
					} else {
						atomic.StoreInt32(&configRequestInFlight, 0)
					}
				}

				if sessErr != nil {
					if ctx.Err() != nil {
						return
					}
					if errors.Is(sessErr, errConfigDenied) || errors.Is(sessErr, errConfigUnavailable) {
						failConfig(sessErr)
						return
					}
					errStr := sessErr.Error()
					errStrLower := strings.ToLower(errStr)

					turnAllocAttrMissing := strings.Contains(errStrLower, "turn allocate") &&
						strings.Contains(errStrLower, "attribute not found")
					turnCredRefreshNeeded := turnAllocAttrMissing ||
						strings.Contains(errStrLower, "turn allocate auth") ||
						strings.Contains(errStrLower, "invalid credential") ||
						strings.Contains(errStrLower, "stale nonce") ||
						strings.Contains(errStrLower, "allocation mismatch") ||
						strings.Contains(errStrLower, "error 508") ||
						strings.Contains(errStrLower, "turn квота") ||
						strings.Contains(errStrLower, "quota")

					if strings.Contains(errStrLower, "rate limit") ||
						strings.Contains(errStrLower, "flood control") ||
						strings.Contains(errStrLower, "ip mismatch") ||
						strings.Contains(errStrLower, "error 29") {
						errStr += " (ошибка со стороны ВК)"
					}

					if strings.Contains(errStr, "хеш мёртв") ||
						strings.Contains(errStr, "FATAL_AUTH") {
						log.Printf("[ВОРКЕР #%d] Фатальная ошибка: %s", wid, errStr)
						return
					}

					attempt++
					if turnAllocAttrMissing {
						log.Printf("[ВОРКЕР #%d] [TURN] Allocate вернул неполный ответ, обновляем TURN-креды и повторяем (попытка %d): %s", wid, attempt, errStr)
						refreshCreds("TURN Allocate attribute-not-found")
					} else if turnCredRefreshNeeded {
						log.Printf("[ВОРКЕР #%d] [TURN] Ошибка allocation/кредов, обновляем TURN-креды и повторяем (попытка %d): %s", wid, attempt, errStr)
						refreshCreds("TURN allocation error")
					} else {
						log.Printf("[ВОРКЕР #%d] Ошибка (попытка %d): %s", wid, attempt, errStr)
					}

					isStunDeath := strings.Contains(errStrLower, "error 29") ||
						strings.Contains(errStrLower, "cannot create socket")

					if isStunDeath {
						log.Printf("[ВОРКЕР #%d] Невосстановимая TURN/STUN ошибка, завершение: %s", wid, errStr)
						return
					}
				}

				if ctx.Err() != nil {
					return
				}

				retryDelay := time.Duration(5+rand.Intn(11)) * time.Second
				select {
				case <-time.After(retryDelay):
				case <-ctx.Done():
					return
				}
			}
		}(wid)

		time.Sleep(200 * time.Millisecond)
	}

	if signalSpawn != nil {
		close(signalSpawn)
	}

	wg.Wait()
	log.Printf("[ГРУППА #%d] Все воркеры группы завершились.", groupID)
}

func getInitialCredentials(ctx context.Context, hashes []string, streamID int, fetch func(context.Context, string, int) (string, string, []string, error)) (int, *Credentials, error) {
	guestBackup := false
	for i, hash := range hashes {
		if err := ctx.Err(); err != nil {
			return 0, nil, err
		}
		user, pass, addresses, err := fetch(ctx, hash, streamID)
		if err == nil {
			return i, &Credentials{User: user, Pass: pass, TurnURLs: addresses, CacheStreamID: streamID}, nil
		}
		if callErr, ok := asCallUnavailableError(err); !ok || i == len(hashes)-1 || !tryAnotherVKCall(callErr.Code, &guestBackup) {
			return 0, nil, err
		}
	}
	return 0, nil, errors.New("не заданы ссылки звонков VK")
}

func tryAnotherVKCall(code int, guestBackup *bool) bool {
	if *guestBackup {
		return false
	}
	// Разрешение гостевого входа относится к конкретному звонку. Проверяем
	// одну другую настроенную ссылку и прекращаем запуск, если она тоже недоступна.
	if vkCallRequiresLogin(code) {
		*guestBackup = true
		return true
	}
	// Коды «звонок не найден» и «недействительная ссылка» в VK Calls и legacy API.
	return code == 951 || code == 954 || code == 9000 || code == 9008
}

func vkCallRequiresLogin(code int) bool { return code == 960 || code == 9005 }

func vkCallStartupError(code int) error {
	if vkCallRequiresLogin(code) {
		return fmt.Errorf("vkturn: VK запросил авторизацию при получении данных TURN (код %d)", code)
	}
	return fmt.Errorf("vkturn: звонок VK недоступен (код %d)", code)
}

func initialCredentialsError(err error) error {
	if errors.Is(err, context.Canceled) {
		return errAborted
	}
	if callErr, ok := asCallUnavailableError(err); ok {
		return vkCallStartupError(callErr.Code)
	}
	message := strings.ToLower(err.Error())
	switch {
	case strings.Contains(message, "captcha"), strings.Contains(message, "капч"):
		return errors.New("vkturn: VK запросил проверку при получении данных TURN")
	case strings.Contains(message, "rate limit"), strings.Contains(message, "error_code:29"), strings.Contains(message, "error_code: 29"):
		return errors.New("vkturn: VK ограничил частоту запросов данных TURN")
	default:
		return errors.New("vkturn: не удалось получить данные TURN от VK")
	}
}

func ParseHashes(raw string) []string {
	var result []string
	seen := make(map[string]struct{})
	for _, h := range strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\r' || r == '\t' || r == ' '
	}) {
		h = normalizeVKJoinHash(h)
		if h != "" {
			if _, exists := seen[h]; exists {
				continue
			}
			seen[h] = struct{}{}
			result = append(result, h)
		}
	}
	return result
}

func normalizeVKJoinHash(input string) string {
	s := strings.Trim(strings.TrimSpace(input), "<>\"'")
	if s == "" {
		return ""
	}

	lower := strings.ToLower(s)
	if idx := strings.Index(lower, "/call/join/"); idx >= 0 {
		s = s[idx+len("/call/join/"):]
	} else if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return ""
	}

	if idx := strings.IndexAny(s, "?#/"); idx != -1 {
		s = s[:idx]
	}
	return strings.Trim(strings.TrimSpace(s), "/")
}

type TurnParams struct {
	Host      string
	Port      string
	Hashes    []string
	WrapKey   []byte
	ObfsMode  string
	OwnedTURN *OwnedTURNConfig
}

type Credentials struct {
	User          string
	Pass          string
	TurnURLs      []string
	CacheStreamID int
}
