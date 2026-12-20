// Binary `vantaloom-plugin-machine-files` serves `MachineFilesService` out-of-process over stdio Yamux.
package main

import (
	"net/http"

	"vantaloom.dev/plugins/machine-files/service"
	"vantaloom.dev/proto/gen/vantaloom/plugins/machine_files/v1/machine_filesv1connect"
	"vantaloom.dev/sdk/go/plugin"
	"vantaloom.dev/sdk/go/transport"
)

func main() {
	plugin.Run("builtin.machine-files", func(env plugin.RuntimeEnv, _ *plugin.Scope, mux *http.ServeMux) error {
		svc := service.NewHandlerWithDataDir(env.DataDir)
		svc.SetNodeID(env.EffectiveNodeID())
		path, h := machine_filesv1connect.NewMachineFilesServiceHandler(svc, transport.DefaultHandlerOptions()...)
		mux.Handle(path, h)
		return nil
	})
}
