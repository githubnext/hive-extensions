// Command shader is the Hive shader extension: live Metal fragment shaders in native surface panes, driven by
// shared dials and by agents through MCP tools. See ../../README.md.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	shaderext "github.com/githubnext/hive-extensions/src/shader"
	"github.com/githubnext/hive-extensions/src/shader/internal/app"
	"github.com/githubnext/hive-extensions/src/shader/internal/render"
	"github.com/githubnext/hive-extensions/src/shader/internal/rpc"
	"github.com/githubnext/hive-extensions/src/shader/internal/uniforms"
	"github.com/githubnext/hive-extensions/src/shader/internal/watch"
)

func main() {
	dir := flag.String("dir", defaultDir(), "folder of .metal shaders (starters are copied in once)")
	fps := flag.Int("fps", 60, "frames per second")
	flag.Parse()
	if err := run(*dir, *fps); err != nil {
		fmt.Fprintln(os.Stderr, "shader:", err)
		os.Exit(1)
	}
}

// defaultDir is $HIVE_SHADER_DIR, else shaders/ in the extension's data folder ($HIVE_EXTENSION_DATA), else in the
// user config folder.
func defaultDir() string {
	if d := os.Getenv("HIVE_SHADER_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("HIVE_EXTENSION_DATA"); d != "" {
		return filepath.Join(d, "shaders")
	}
	if d, err := os.UserConfigDir(); err == nil {
		return filepath.Join(d, "hive-shader", "shaders")
	}
	return "shaders"
}

func run(dir string, fps int) error {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	conn := rpc.NewConn(os.Stdout)
	pres, err := render.New(conn)
	if err != nil {
		conn.Log(fmt.Sprintf("no Metal (%v): shaders won't draw", err))
		pres = render.NewStub(conn)
	}
	engine := render.NewEngine(pres, fps)
	a, err := app.New(conn, engine, uniforms.New(nil), dir, shaderext.Starters())
	if err != nil {
		return err
	}
	go engine.Run(ctx, a.Frame, a.Report)
	a.LoadAll()
	go watch.New(dir, 0).Run(ctx, a.Reload)

	err = rpc.Serve(ctx, os.Stdin, conn, a)
	cancel()
	<-engine.Done() // the Presenter has cleared every surface
	return err
}
