package llm

import (
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadChatStream(t *testing.T) {
	const text = "data: {\"choices\":[{\"delta\":{\"content\":\"正文\"}}]}\n\n"
	const usage = "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1}}\n\n"
	const done = "data: [DONE]\n\n"

	t.Run("完整回复", func(t *testing.T) {
		reply, err := readChatStream(strings.NewReader(text+usage+done), nil)
		if err != nil || reply.Content != "正文" || reply.Usage == nil || reply.Usage.PromptTokens != 3 {
			t.Fatalf("reply=%+v err=%v", reply, err)
		}
	})
	t.Run("缺少结束标记", func(t *testing.T) {
		reply, err := readChatStream(strings.NewReader(text+usage), nil)
		if !errors.Is(err, io.ErrUnexpectedEOF) || reply.Content != "" || reply.Usage == nil {
			t.Fatalf("应拒绝不完整的正文并保留已报告用量：reply=%+v err=%v", reply, err)
		}
	})
	t.Run("格式错误", func(t *testing.T) {
		if _, err := readChatStream(strings.NewReader(text+"data: {\n\n"+done), nil); err == nil {
			t.Fatal("应拒绝错误分片")
		}
	})
}
