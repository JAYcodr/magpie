package fingerprint

import (
	"bytes"
	"errors"
	"sort"
	"strings"

	"github.com/tidwall/gjson"
)

var errReply = errors.New("incomplete probe reply")

func finalText(v gjson.Result) string {
	var b strings.Builder
	for _, item := range v.Get("output").Array() {
		if item.Get("type").String() != "message" || item.Get("role").String() != "assistant" {
			continue
		}
		for _, part := range item.Get("content").Array() {
			if part.Get("type").String() == "output_text" {
				b.WriteString(part.Get("text").String())
			}
		}
	}
	return b.String()
}

func Text(raw []byte) (string, error) {
	if gjson.ValidBytes(raw) {
		v := gjson.ParseBytes(raw)
		if v.Get("error").Exists() && v.Get("error").Type != gjson.Null {
			return "", errReply
		}
		if v.Get("status").String() == "completed" {
			if s := finalText(v); s != "" {
				return s, nil
			}
		}
		if v.Get("choices.0.finish_reason").String() == "stop" && v.Get("choices.0.message.role").String() == "assistant" {
			if s := v.Get("choices.0.message.content"); s.Type == gjson.String && s.Str != "" {
				return s.Str, nil
			}
		}
		return "", errReply
	}
	parts := map[int][]string{}
	done, chat, stop := false, false, false
	var full string
	raw = bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
	for _, block := range bytes.Split(raw, []byte("\n\n")) {
		var lines []string
		for _, l := range bytes.Split(block, []byte("\n")) {
			if v, ok := bytes.CutPrefix(l, []byte("data:")); ok {
				lines = append(lines, strings.TrimSpace(string(v)))
			}
		}
		if len(lines) == 0 {
			continue
		}
		data := strings.Join(lines, "\n")
		if data == "[DONE]" {
			if chat {
				done = stop
			}
			continue
		}
		if !gjson.Valid(data) || done {
			return "", errReply
		}
		v := gjson.Parse(data)
		if v.Get("error").IsObject() {
			return "", errReply
		}
		switch v.Get("type").String() {
		case "response.output_text.delta":
			if chat {
				return "", errReply
			}
			i := int(v.Get("output_index").Int())
			parts[i] = append(parts[i], v.Get("delta").String())
		case "response.completed":
			if chat || v.Get("response.status").String() != "completed" {
				return "", errReply
			}
			done = true
			full = finalText(v.Get("response"))
		case "response.failed", "response.incomplete", "error":
			return "", errReply
		case "":
			if !v.Get("choices").IsArray() || (!chat && len(parts) > 0) {
				return "", errReply
			}
			chat = true
			for _, c := range v.Get("choices").Array() {
				if c.Get("index").Int() != 0 || stop {
					return "", errReply
				}
				parts[0] = append(parts[0], c.Get("delta.content").String())
				if c.Get("finish_reason").String() == "stop" {
					stop = true
				}
			}
		}
	}
	if !done {
		return "", errReply
	}
	var indexes []int
	for i := range parts {
		indexes = append(indexes, i)
	}
	sort.Ints(indexes)
	var b strings.Builder
	for _, i := range indexes {
		b.WriteString(strings.Join(parts[i], ""))
	}
	if b.Len() == 0 && full != "" {
		return full, nil
	}
	if b.Len() == 0 || full != "" && full != b.String() {
		return "", errReply
	}
	return b.String(), nil
}
