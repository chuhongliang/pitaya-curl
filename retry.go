package curl

import (
	"errors"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	defaultRetryDelay    = 100 * time.Millisecond
	defaultRetryMaxDelay = 2 * time.Second
	defaultRetryFactor   = 2
)

// RetryDecider can override the status and transport-error retry decision.
// It is called only for methods allowed by RetryConfig.Methods.
type RetryDecider func(method string, response *http.Response, err error) bool

// RetryConfig defines an explicit retry policy. MaxAttempts includes the
// initial request; zero disables retries by selecting one attempt.
type RetryConfig struct {
	MaxAttempts       int
	InitialDelay      time.Duration
	MaxDelay          time.Duration
	Multiplier        float64
	Jitter            float64
	Methods           []string
	StatusCodes       []int
	RespectRetryAfter bool
	ShouldRetry       RetryDecider
}

func normalizeRetryConfig(config RetryConfig) (RetryConfig, error) {
	if config.MaxAttempts < 0 {
		return RetryConfig{}, errors.New("pitaya-curl: retry max attempts cannot be negative")
	}
	if config.MaxAttempts == 0 {
		config.MaxAttempts = 1
	}
	if config.InitialDelay < 0 || config.MaxDelay < 0 {
		return RetryConfig{}, errors.New("pitaya-curl: retry delays cannot be negative")
	}
	if config.InitialDelay == 0 {
		config.InitialDelay = defaultRetryDelay
	}
	if config.MaxDelay == 0 {
		config.MaxDelay = defaultRetryMaxDelay
	}
	if config.MaxDelay < config.InitialDelay {
		return RetryConfig{}, errors.New("pitaya-curl: retry max delay cannot be less than initial delay")
	}
	if config.Multiplier < 0 {
		return RetryConfig{}, errors.New("pitaya-curl: retry multiplier cannot be negative")
	}
	if config.Multiplier == 0 {
		config.Multiplier = defaultRetryFactor
	}
	if config.Multiplier < 1 {
		return RetryConfig{}, errors.New("pitaya-curl: retry multiplier must be at least one")
	}
	if config.Jitter < 0 || config.Jitter > 1 {
		return RetryConfig{}, errors.New("pitaya-curl: retry jitter must be between zero and one")
	}

	if len(config.Methods) == 0 {
		config.Methods = []string{
			http.MethodGet,
			http.MethodHead,
			http.MethodOptions,
			http.MethodPut,
			http.MethodDelete,
		}
	} else {
		config.Methods = append([]string(nil), config.Methods...)
		for i, method := range config.Methods {
			method = strings.ToUpper(strings.TrimSpace(method))
			if method == "" {
				return RetryConfig{}, errors.New("pitaya-curl: retry method cannot be empty")
			}
			config.Methods[i] = method
		}
	}
	if len(config.StatusCodes) == 0 {
		config.StatusCodes = []int{408, 425, 429, 500, 502, 503, 504}
	} else {
		config.StatusCodes = append([]int(nil), config.StatusCodes...)
		for _, status := range config.StatusCodes {
			if status < 100 || status > 599 {
				return RetryConfig{}, errors.New("pitaya-curl: retry status code must be between 100 and 599")
			}
		}
	}
	return config, nil
}

func (config RetryConfig) allowsMethod(method string) bool {
	method = strings.ToUpper(method)
	for _, allowed := range config.Methods {
		if method == allowed {
			return true
		}
	}
	return false
}

func (config RetryConfig) allowsStatus(status int) bool {
	for _, allowed := range config.StatusCodes {
		if status == allowed {
			return true
		}
	}
	return false
}

func (config RetryConfig) shouldRetry(method string, response *http.Response, err error) bool {
	if !config.allowsMethod(method) {
		return false
	}
	if config.ShouldRetry != nil {
		return config.ShouldRetry(method, response, err)
	}
	if err != nil {
		return true
	}
	return response != nil && config.allowsStatus(response.StatusCode)
}

func (config RetryConfig) delay(attempt int, response *http.Response) time.Duration {
	if config.RespectRetryAfter && response != nil {
		if delay, ok := retryAfterDelay(response.Header.Get("Retry-After"), time.Now()); ok {
			if delay > config.MaxDelay {
				return config.MaxDelay
			}
			return delay
		}
	}
	exponent := math.Pow(config.Multiplier, float64(attempt-1))
	delay := time.Duration(float64(config.InitialDelay) * exponent)
	if delay > config.MaxDelay || delay < 0 {
		delay = config.MaxDelay
	}
	if config.Jitter > 0 {
		fraction := rand.Float64()
		factor := 1 - config.Jitter + 2*config.Jitter*fraction
		delay = time.Duration(float64(delay) * factor)
		if delay > config.MaxDelay {
			delay = config.MaxDelay
		}
	}
	return delay
}

func retryAfterDelay(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil {
		if seconds < 0 {
			return 0, false
		}
		if seconds > math.MaxInt64/int64(time.Second) {
			return time.Duration(math.MaxInt64), true
		}
		return time.Duration(seconds) * time.Second, true
	}
	when, err := http.ParseTime(value)
	if err != nil {
		return 0, false
	}
	if delay := when.Sub(now); delay > 0 {
		return delay, true
	}
	return 0, true
}
