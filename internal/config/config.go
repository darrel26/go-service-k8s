package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/joho/godotenv"
	"github.com/spf13/viper"
)

type Config struct {
	Server
}

type Server struct {
	Grace
	HTTP
	Log
}

type HTTP struct {
	Address      string
	Port         string
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

type Grace struct {
	ShutDownTimeout time.Duration
}

type Log struct {
	Instrumentation string
	Level           string
	Otel
}

type Otel struct {
	Enabled bool
}

// projectRoot resolves the repository root from this source file's location,
// so config loading does not depend on the process working directory.
// It walks up from cmd/config/config.go until it finds go.mod.
func projectRoot() (string, error) {
	// runtime.Caller(0) reports the compile-time path of this file, which is
	// present both in `go run`/debug builds and in normal builds from source.
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("cannot determine source file path")
	}

	dir := filepath.Dir(thisFile)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %s", thisFile)
		}
		dir = parent
	}
}

func InitConfig() (*Config, error) {
	// CONFIG_PATH overrides the default location. Containers have no source
	// tree, so runtime.Caller cannot find go.mod there; in that case the
	// runtime image provides etc/conf.yaml and sets CONFIG_PATH to its dir.
	configPath := os.Getenv("CONFIG_PATH")
	if configPath == "" {
		root, err := projectRoot()
		if err != nil {
			return nil, err
		}
		configPath = filepath.Join(root, "etc")

		// Load .env into the process environment. Missing .env is fine, because
		// real environment variables (set by the shell or Kubernetes) take
		// precedence over file values - godotenv.Load does not overwrite
		// existing variables. Skipped when CONFIG_PATH is set, since that means
		// env vars are supplied by the runtime.
		if err := godotenv.Load(filepath.Join(root, ".env")); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("load .env: %w", err)
		}
	}

	v := viper.New()

	v.AddConfigPath(configPath)
	v.SetConfigName("conf")
	v.SetConfigType("yaml")

	if err := v.ReadInConfig(); err != nil {
		log.Fatalf("read config from %s: %v", configPath, err)
		return nil, errors.New("read config error")
	}

	// Bind env vars explicitly so they are applied during Unmarshal.
	// AutomaticEnv alone is ignored by Unmarshal.
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	conf := &Config{}
	if err := v.Unmarshal(conf); err != nil {
		log.Fatalf("decode config: %v", err)
		return nil, errors.New("decode config error")
	}

	return conf, nil
}
