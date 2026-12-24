// Package deps keeps modules in go.mod before the packages that use them exist, so agents
// working in parallel do not each edit go.mod. Delete this file once every package below is
// imported by real code.
package deps

import (
	_ "github.com/coreos/go-oidc/v3/oidc"
	_ "github.com/robfig/cron/v3"
	_ "golang.org/x/oauth2"
	_ "google.golang.org/api/gmail/v1"
	_ "google.golang.org/api/option"
)
