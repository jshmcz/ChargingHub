package config

import (
	"fmt"
	"os"
	"strings"
)

// Config 是应用的全部可配置项。
type Config struct {
	Port       string
	DevicePort string
	DBPath     string
	SecretKey  string
	StaticDir  string
	MobileDir  string
	// AdminInitialPassword 仅用于首次部署创建超管，未设置时生成一次性随机口令。
	AdminInitialPassword string
	// CORSOrigin 允许的跨域来源；留空表示不限制（仅建议内网开发时使用）。
	CORSOrigin string
	// AllowInsecureSecret 允许使用弱 SECRET_KEY 启动（仅本地开发）。
	AllowInsecureSecret bool
	// Version 应用版本号，随构建注入。
	Version string
}

// devSecretKey 是开发用的默认密钥。生产环境用它启动会直接失败，
// 因为 SMTP 密码等敏感数据都用它派生 AES 密钥，泄露等同于凭据泄露。
const devSecretKey = "dev-secret-change-me"

// Load 读取配置并做必要校验。
//
// SECRET_KEY 用于派生 SMTP 密码等敏感数据的加密密钥（见 app/helpers.go 的 AES-GCM）。
// 此前默认值是公开已知的 dev-secret-change-me，忘记改就等于没有加密，
// 因此这里改成：未设置或仍为默认值时直接拒绝启动。
func Load() Config {
	cfg := Config{
		Port:                 env("PORT", "8080"),
		DevicePort:           env("DEVICE_PORT", "35447"),
		DBPath:               env("DB_PATH", "data/charginghub.db"),
		SecretKey:            env("SECRET_KEY", ""),
		StaticDir:            env("STATIC_DIR", "web/admin/dist"),
		MobileDir:            env("MOBILE_DIR", "web/mobile/dist"),
		AdminInitialPassword: env("ADMIN_INITIAL_PASSWORD", ""),
		CORSOrigin:           env("CORS_ORIGIN", ""),
		AllowInsecureSecret:  strings.EqualFold(env("ALLOW_INSECURE_SECRET", ""), "true"),
		Version:              env("APP_VERSION", "dev"),
	}
	if err := cfg.validate(); err != nil {
		fmt.Fprintf(os.Stderr, "配置校验失败: %v\n", err)
		os.Exit(1)
	}
	return cfg
}

func (c *Config) validate() error {
	key := strings.TrimSpace(c.SecretKey)
	if key == "" {
		if !c.AllowInsecureSecret {
			return fmt.Errorf("必须设置 SECRET_KEY 环境变量（用于加密 SMTP 密码等敏感数据）。" +
				"可用 `openssl rand -hex 32` 生成；本地开发可设 ALLOW_INSECURE_SECRET=true 跳过")
		}
		c.SecretKey = devSecretKey
		return nil
	}
	if key == devSecretKey || key == "请改成你自己的随机字符串" {
		if !c.AllowInsecureSecret {
			return fmt.Errorf("SECRET_KEY 仍是默认占位值，必须改成随机字符串。" +
				"可用 `openssl rand -hex 32` 生成；本地开发可设 ALLOW_INSECURE_SECRET=true 跳过")
		}
	}
	if len(key) < 16 {
		return fmt.Errorf("SECRET_KEY 长度至少 16 位（建议 32 位随机十六进制）")
	}
	return nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
