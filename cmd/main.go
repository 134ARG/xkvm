package main

import (
	"flag"
	"fmt"
	"os"

	kvm "github.com/134ARG/xkvm"
	"github.com/134ARG/xkvm/internal/native"
	"github.com/134ARG/xkvm/internal/vfd"
)

func main() {
	version := flag.Bool("version", false, "print version and exit")
	versionJSON := flag.Bool("version-json", false, "print version as json and exit")
	component := flag.String("subcomponent", "", "native or vfd helper")
	device := flag.String("vfd-device", "", "VFD device path")
	brightness := flag.Int("vfd-brightness", vfd.DefaultBrightness, "Initial VFD brightness (1-240)")
	flag.Parse()

	if *version || *versionJSON {
		data, err := kvm.GetVersionData(*versionJSON)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(string(data))
		return
	}

	switch *component {
	case "":
		kvm.Main()
	case "native":
		native.RunNativeProcess()
	case "vfd":
		vfd.RunVFDProcess(*device, *brightness)
	default:
		fmt.Fprintf(os.Stderr, "unknown subcomponent %q\n", *component)
		os.Exit(2)
	}
}
