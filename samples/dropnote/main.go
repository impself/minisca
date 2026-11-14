// dropnote 入口：解析参数并启动 HTTP 服务。
package main

import (
	"flag"
	"log"
	"net/http"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8931", "监听地址")
	dataDir := flag.String("data", "./data", "数据目录")
	flag.Parse()

	srv := NewServer(*dataDir)
	log.Printf("dropnote listening on %s (data: %s)", *addr, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, srv))
}
