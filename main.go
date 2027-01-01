package main

/*
#include <stdint.h>
*/
import "C"

import (
	_ "embed"
	"unsafe"

	"cpa-usage-stats/internal/plugin"
	"github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi/v2/native"
)

//go:embed web/dist/index.html
var embeddedDashboardHTML []byte

func init() {
	plugin.GetInstance().SetEmbeddedHTML(embeddedDashboardHTML)
}

func main() {}

//export cliproxy_plugin_init_v2
func cliproxy_plugin_init_v2(host, pluginAPI unsafe.Pointer) C.int {
	// 作者：long。8.2.0 宿主使用 ABI v2 的类型化帧；shutdown 回调负责在卸载时排空队列并关闭存储。
	return C.int(native.Init(host, pluginAPI, plugin.GetInstance().HandleV2, plugin.GetInstance().HandleShutdown))
}
