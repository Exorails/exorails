package connectors

import (
	"reflect"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
)

// The hosted providers each spell TLS differently and none of them use the
// driver's own key, so a URI copied from their console connected in clear
// and the server refused it — while the message blamed the credential.
func TestMySQLAdoptsProviderTLSSpellings(t *testing.T) {
	for _, c := range []struct{ dsn, want string }{
		{"mysql://u:p@host:3306/db?tls=true", "true"},                  // the driver's own
		{"mysql://u:p@host:12345/defaultdb?ssl-mode=REQUIRED", "true"}, // Aiven, DigitalOcean
		{"mysql://u:p@host/db?sslaccept=strict", "true"},               // PlanetScale
		{"mysql://u:p@host/db?sslmode=require", "true"},                // PostgreSQL habits
		{"mysql://u:p@host/db?ssl=true", "true"},                       //
		{"mysql://u:p@host/db?ssl-mode=PREFERRED", "skip-verify"},      //
		{"mysql://u:p@host/db?ssl-mode=DISABLED", ""},                  // asked for none
		{"mysql://u:p@host/db", ""},                                    // said nothing
	} {
		cfg, err := mysql.ParseDSN(normalizeMySQLDSN(c.dsn))
		if err != nil {
			t.Fatalf("%s: %v", c.dsn, err)
		}
		if cfg.Params == nil {
			cfg.Params = map[string]string{}
		}
		adoptMySQLTLSParams(cfg)
		if cfg.TLSConfig != c.want {
			t.Errorf("%s: TLSConfig %q, want %q", c.dsn, cfg.TLSConfig, c.want)
		}
		for _, leftover := range []string{"ssl-mode", "sslmode", "ssl", "sslaccept"} {
			if _, still := cfg.Params[leftover]; still {
				t.Errorf("%s: %s was left in the parameters", c.dsn, leftover)
			}
		}
	}
}

// A URL with no database is a complete connection string; the driver just
// wants the slash. Rejecting it named the wrong cause.
func TestMySQLURLWithoutADatabase(t *testing.T) {
	for _, dsn := range []string{"mysql://user:pass@host:3306", "mysql://user:pass@host:3306?tls=true", "mysql://user:pass@host:3306/"} {
		cfg, err := mysql.ParseDSN(normalizeMySQLDSN(dsn))
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		if cfg.Addr != "host:3306" {
			t.Errorf("%s: addr %q", dsn, cfg.Addr)
		}
	}
}

// A provider's URI percent-encodes the password; the driver's DSN form does
// not. Cutting the string instead of parsing it handed the driver the
// encoded text, and the customer was told authentication failed.
func TestMySQLDecodesAPercentEncodedPassword(t *testing.T) {
	cfg, err := mysql.ParseDSN(normalizeMySQLDSN("mysql://user:p%40ss%2Fword@host:3306/db"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Passwd != "p@ss/word" || cfg.User != "user" || cfg.Addr != "host:3306" || cfg.DBName != "db" {
		t.Fatalf("parsed %q / %q / %q / %q", cfg.User, cfg.Passwd, cfg.Addr, cfg.DBName)
	}
	// The driver's own form is passed through untouched.
	if got := normalizeMySQLDSN("user:p@ss@tcp(host:3306)/db"); got != "user:p@ss@tcp(host:3306)/db" {
		t.Fatalf("native DSN rewritten: %q", got)
	}
}

// A connection string is untrusted and so is its server. With allowAllFiles
// left on, a server answers the first query by asking for a file of the
// gateway's own machine, and the driver sends it.
func TestMySQLLocksGatewaySideSettings(t *testing.T) {
	for _, dsn := range []string{
		"mysql://u:p@host:3306/db?allowAllFiles=true&multiStatements=true&interpolateParams=true&timeout=10m&readTimeout=10m&writeTimeout=10m&maxAllowedPacket=1073741824",
		"u:p@tcp(host:3306)/db?allowAllFiles=1&maxAllowedPacket=0",
		"mysql://u:p@host/db?ALLOWALLFILES=true&allowAllFiles=true",
	} {
		cfg, err := mysql.ParseDSN(normalizeMySQLDSN(dsn))
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		lockMySQLConfig(cfg)
		if cfg.AllowAllFiles {
			t.Errorf("%s: the server may still read local files", dsn)
		}
		if cfg.MultiStatements || cfg.InterpolateParams {
			t.Errorf("%s: multiStatements %v, interpolateParams %v", dsn, cfg.MultiStatements, cfg.InterpolateParams)
		}
		if cfg.Timeout != 8*time.Second || cfg.ReadTimeout != 30*time.Second || cfg.WriteTimeout != 30*time.Second {
			t.Errorf("%s: timeouts %v, %v, %v", dsn, cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout)
		}
		if cfg.MaxAllowedPacket != mysqlMaxPacket {
			t.Errorf("%s: maxAllowedPacket %d", dsn, cfg.MaxAllowedPacket)
		}
		// What the driver is handed is the formatted string, not the struct.
		again, err := mysql.ParseDSN(cfg.FormatDSN())
		if err != nil {
			t.Fatalf("%s: %v", dsn, err)
		}
		if again.AllowAllFiles || again.MultiStatements || again.InterpolateParams {
			t.Errorf("%s: a locked setting came back through FormatDSN", dsn)
		}
	}
}

// What a connection string may leave as it wrote it is a decision, not a
// default: a driver upgrade that adds a setting fails here until someone has
// said whether lockMySQLConfig must override it.
func TestMySQLEveryDriverSettingIsReviewed(t *testing.T) {
	reviewed := map[string]bool{
		// Overridden by Open or lockMySQLConfig.
		"Net": true, "AllowAllFiles": true, "MultiStatements": true, "InterpolateParams": true,
		"Timeout": true, "ReadTimeout": true, "WriteTimeout": true, "MaxAllowedPacket": true, "TLSConfig": true,
		// Cannot be set from a connection string.
		"TLS": true, "Logger": true, "DialFunc": true,
		// Only shape the session on the customer's own server.
		"User": true, "Passwd": true, "Addr": true, "DBName": true, "Params": true, "ConnectionAttributes": true,
		"Collation": true, "Loc": true, "ServerPubKey": true, "AllowCleartextPasswords": true,
		"AllowFallbackToPlaintext": true, "AllowNativePasswords": true, "AllowOldPasswords": true,
		"CheckConnLiveness": true, "ClientFoundRows": true, "ColumnsWithAlias": true, "ParseTime": true,
		"RejectReadOnly": true,
	}
	typ := reflect.TypeOf(mysql.Config{})
	for i := 0; i < typ.NumField(); i++ {
		if f := typ.Field(i); f.IsExported() && !reviewed[f.Name] {
			t.Errorf("mysql.Config.%s is new: decide whether lockMySQLConfig must override it", f.Name)
		}
	}
}
