//go:build !windows

package main

import "fmt"

// The window needs Wails and WebView2, so only Windows builds it. The App glue in
// app.go is portable and tested everywhere.
func main() { fmt.Println(appName + " runs on Windows only.") }
