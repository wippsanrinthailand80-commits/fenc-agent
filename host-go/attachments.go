package main

// @file attachments: `@path` or `@path#20-45` injects file text (or a line
// range) into the prompt before it reaches the LLM. Tokens that do not resolve
// to an existing file inside the workspace are left untouched.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var attachmentRe = regexp.MustCompile(`@([^\s@#]+)(?:#(\d+)(?:-(\d+))?)?`)

const maxAttachTotal = 64 * 1024

func expandAttachments(root, prompt string) (string, []string) {
	matches := attachmentRe.FindAllStringSubmatchIndex(prompt, -1)
	if len(matches) == 0 {
		return prompt, nil
	}

	var b strings.Builder
	var attached []string
	used := 0
	for _, m := range matches {
		token := prompt[m[0]:m[1]]
		pathToken := prompt[m[2]:m[3]]
		start, end := 0, 0
		if m[4] >= 0 {
			start, _ = strconv.Atoi(prompt[m[4]:m[5]])
		}
		if m[6] >= 0 {
			end, _ = strconv.Atoi(prompt[m[6]:m[7]])
		}
		p, err := safeResolve(root, pathToken)
		if err != nil {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || info.IsDir() || info.Size() > maxAttachTotal || used+int(info.Size()) > maxAttachTotal {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text := string(data)
		if start > 0 {
			lines := strings.Split(text, "\n")
			if start > len(lines) {
				continue
			}
			if end < start || end > len(lines) {
				end = len(lines)
			}
			text = strings.Join(lines[start-1:end], "\n")
			token = fmt.Sprintf("@%s#%d-%d", pathToken, start, end)
		}
		rel, _ := filepathRel(root, p)
		fmt.Fprintf(&b, "\n<attached path=%q>\n%s\n</attached>\n", rel, text)
		attached = append(attached, rel)
		used += len(text)
		// replace token in prompt (only if we actually attached it)
		_ = token
	}

	if len(attached) == 0 {
		return prompt, nil
	}
	// rebuild prompt with unresolved tokens kept and resolved tokens marked
	out := attachmentRe.ReplaceAllStringFunc(prompt, func(tok string) string {
		for _, rel := range attached {
			if strings.HasPrefix(tok, "@"+rel) {
				return "(attached: " + rel + ")"
			}
		}
		return tok
	})
	return out + b.String(), attached
}

func filepathRel(root, path string) (string, error) {
	return filepath.Rel(root, path)
}
