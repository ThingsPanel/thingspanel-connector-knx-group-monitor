// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"fmt"
	mqtt "github.com/eclipse/paho.mqtt.golang"
	"math"
	"strings"
	"time"
)

func (h *handler) subscribeControl(c mqtt.Client, id string, cfg map[string]any) {
	number := value(cfg, "device_number")
	if number == "" || strings.ContainsAny(number, "/+#") {
		return
	}
	prefix := "plugin/knx-group-monitor/devices/command/" + number + "/"
	token := c.Subscribe(prefix+"+", 1, func(client mqtt.Client, m mqtt.Message) {
		messageID := strings.TrimPrefix(m.Topic(), prefix)
		if messageID == "" || strings.ContainsAny(messageID, "/+#") || len(messageID) > 128 {
			return
		}
		body := append([]byte(nil), m.Payload()...)
		retained := m.Retained()
		go func() {
			h.controlMu.Lock()
			defer h.controlMu.Unlock()
			key := id + "/" + messageID
			err := fmt.Errorf("retained, invalid, or duplicate command")
			var data map[string]any
			if !retained && len(body) <= 4096 && !h.seenCommands[key] {
				// Fail closed when the bounded process-lifetime deduplication table fills.
				if len(h.seenCommands) < 10000 {
					h.seenCommands[key] = true
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					data, err = h.control(ctx, id, cfg, body)
					cancel()
				}
			}
			ack := map[string]any{"device_id": id, "result": 0, "message": "readback confirmed"}
			if err != nil {
				ack["result"] = 1
				ack["message"] = err.Error()
			}
			raw, _ := json.Marshal(ack)
			t := client.Publish("devices/command/response/"+messageID, 1, false, raw)
			t.WaitTimeout(3 * time.Second)
			if err == nil {
				raw, _ = json.Marshal(data)
				client.Publish("devices/telemetry", 0, false, raw)
			}
		}()
	})
	token.WaitTimeout(5 * time.Second)
}

func (h *handler) control(ctx context.Context, id string, cfg map[string]any, body []byte) (map[string]any, error) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if !sameConfig(h.bound[id], cfg) || cfg["enable_control"] != true {
		return nil, fmt.Errorf("control disabled or stale binding")
	}
	normalized, e := driverConfig(cfg)
	if e != nil {
		return nil, e
	}
	bridge, e := parseConfig(normalized)
	if e != nil {
		return nil, e
	}
	var r struct {
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
	}
	if json.Unmarshal(body, &r) != nil {
		return nil, fmt.Errorf("invalid command")
	}
	if len(r.Params) != 1 {
		return nil, fmt.Errorf("only value parameter is allowed")
	}
	v, ok := r.Params["value"]
	if !ok {
		return nil, fmt.Errorf("value required")
	}
	var point *groupPoint
	for i := range bridge.points {
		if bridge.points[i].Address == value(cfg, "remote_id") {
			point = &bridge.points[i]
		}
	}
	if point == nil || point.WriteAddress == "" || point.WriteAddress == point.Address {
		return nil, fmt.Errorf("explicit independent feedback and write address required")
	}
	if _, e = encodeGroupAddress(point.WriteAddress); e != nil {
		return nil, e
	}
	wantMethod := map[string]string{"1.001": "set_switch", "5.001": "set_brightness", "9.001": "set_temperature"}[point.DPT]
	if r.Method != wantMethod || wantMethod == "" {
		return nil, fmt.Errorf("unsupported method for bound DPT")
	}
	apdu, e := encodeControl(point.DPT, v)
	if e != nil {
		return nil, e
	}
	expected, e := decodeDPT(point.DPT, apdu)
	if e != nil {
		return nil, e
	}
	target := *point
	target.Address = point.WriteAddress
	if _, e = exchangeGroup(ctx, bridge, target, apdu); e != nil {
		return nil, e
	}
	for attempt := 0; attempt < 10; attempt++ {
		raw, e := readGroupValue(ctx, bridge, *point)
		if e != nil {
			return nil, e
		}
		got, e := decodeDPT(point.DPT, raw)
		if e != nil {
			return nil, e
		}
		if got == expected {
			return map[string]any{"group_address": point.Address, "dpt": point.DPT, "value": got}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil, fmt.Errorf("write sent but independent feedback unconfirmed")
}
func encodeControl(dpt string, v any) ([]byte, error) {
	if dpt == "1.001" {
		b, ok := v.(bool)
		if !ok {
			return nil, fmt.Errorf("switch value must be boolean")
		}
		n := byte(0x80)
		if b {
			n |= 1
		}
		return []byte{0, n}, nil
	}
	n, ok := v.(float64)
	if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, fmt.Errorf("value must be finite number")
	}
	if dpt == "5.001" {
		if n < 0 || n > 100 {
			return nil, fmt.Errorf("brightness must be 0..100")
		}
		return []byte{0, 0x80, byte(math.Round(n * 255 / 100))}, nil
	}
	if dpt == "9.001" {
		if n < 5 || n > 35 {
			return nil, fmt.Errorf("temperature must be 5..35 Celsius")
		}
		m := math.Round(n * 100)
		exp := byte(0)
		for m > 2047 {
			m = math.Round(m / 2)
			exp++
		}
		return []byte{0, 0x80, exp<<3 | byte(int(m)>>8), byte(int(m))}, nil
	}
	return nil, fmt.Errorf("unsupported writable DPT")
}
