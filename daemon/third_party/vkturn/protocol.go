package vkturn

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

var (
	errConfigUnavailable = errors.New("узел RustleBoost не смог выдать WireGuard-конфигурацию для устройства")
	errConfigDenied      = errors.New("узел RustleBoost отклонил доступ")
)

func RequestConfig(conn net.Conn, localPort, deviceID, password string) (string, error) {
	payload := fmt.Sprintf("GETCONF:%s|%s|%s", localPort, deviceID, password)
	if _, err := conn.Write([]byte(payload)); err != nil {
		return "", fmt.Errorf("отправка GETCONF: %w", err)
	}

	b := make([]byte, 4096)
	if err := conn.SetReadDeadline(time.Now().Add(15 * time.Second)); err != nil {
		return "", fmt.Errorf("установка дедлайна: %w", err)
	}
	n, err := conn.Read(b)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return "", fmt.Errorf("чтение ответа конфига: %w", err)
	}

	resp := string(b[:n])
	if resp == "NOCONF" || resp == "" {
		return "", errConfigUnavailable
	}

	if strings.HasPrefix(resp, "DENIED:") {
		reason := strings.TrimPrefix(resp, "DENIED:")
		switch reason {
		case "wrong_password":
			return "", fmt.Errorf("%w: неверный пароль подключения", errConfigDenied)
		case "expired":
			return "", fmt.Errorf("%w: срок действия пароля истёк", errConfigDenied)
		case "device_mismatch":
			return "", fmt.Errorf("%w: пароль привязан к другому устройству", errConfigDenied)
		case "deactivated":
			return "", fmt.Errorf("%w: пароль деактивирован", errConfigDenied)
		default:
			return "", errConfigDenied
		}
	}

	return resp, nil
}
