package main

// Cloud printer: when the connection is "cloud" the queue does not print over Bluetooth.
// Each label becomes a request (template, fields, copies) that is POSTed to the p1server,
// which renders it with its own profile of the printer and keeps its own counters.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"p1labelstudio/internal/cloud"
	"p1labelstudio/internal/link"
	"p1labelstudio/internal/p1"
	"p1labelstudio/internal/templates"
)

// routePrinter is the queue's printer: the cloud client for the cloud connection, the
// Bluetooth/COM link for everything else.
type routePrinter struct {
	local   Printer
	cloud   *cloud.Printer
	current func() p1.Settings // the settings now: a queued label uses the token fixed since it was prepared
}

func (r *routePrinter) PrintJobs(s p1.Settings, jobs [][]byte, progress link.Progress) error {
	if s.Connection == "cloud" {
		if r.current != nil {
			now := r.current()
			s.CloudURL, s.CloudToken = now.CloudURL, now.CloudToken
		}
		return r.cloud.PrintJobs(s, jobs, progress)
	}
	return r.local.PrintJobs(s, jobs, progress)
}

func (r *routePrinter) Close() { r.local.Close() }

var errCloudLocalOnly = errors.New("This label cannot be sent to a cloud printer: drawings and the calibration label are only printed from this PC. Switch the connection to Bluetooth.")

// buildCloudRequests turns the labels of the entries into the JSON requests the server
// takes (one per entry). A built-in template is sent by name, any other as a whole, so the
// server needs none of the user's template files. The server numbers {counter} labels.
func buildCloudRequests(entries []p1.HistoryEntry, s p1.Settings) ([][]byte, error) {
	var out [][]byte
	for _, e := range entries {
		if strings.HasPrefix(e.Template, templates.DrawingPrefix) {
			return nil, errCloudLocalOnly
		}
		var tpl templates.Template
		var fields map[string]string
		if e.Template == "" { // classic label of the batch tab, or an old history entry
			tpl, fields = templates.Classic(), map[string]string{"qr": e.QR, "caption": e.Caption}
		} else {
			var err error
			if tpl, err = findTemplate(e.Template); err != nil {
				return nil, err
			}
			fields = e.Fields
		}
		req := cloud.Request{Printer: s.CloudPrinter, Fields: formValues(tpl, fields), Copies: max(1, e.Copies)}
		var raw []byte
		var err error
		if templates.IsBuiltin(tpl.Name) {
			raw, err = json.Marshal(tpl.Name)
		} else {
			raw, err = json.Marshal(tpl)
		}
		if err != nil {
			return nil, err
		}
		req.Template = raw
		b, err := json.Marshal(req)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

// cloudClient builds the client from the saved settings.
func (a *App) cloudClient() (*cloud.Client, error) {
	s := a.getSettings()
	return cloud.NewClient(s.CloudURL, s.CloudToken, s.CloudPrinter, nil)
}

// CloudPushSettings sends the label settings of this PC (label type, orientation, offset,
// density...) to the server's profile of the printer, which it uses to render the labels.
// The saved settings are sent: save them first.
func (a *App) CloudPushSettings() error {
	c, err := a.cloudClient()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), cloud.Timeout)
	defer cancel()
	if err := c.PutSettings(ctx, a.getSettings()); err != nil {
		return fmt.Errorf("Could not push the settings: %w", err)
	}
	return nil
}
