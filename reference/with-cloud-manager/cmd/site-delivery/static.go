package main

import (
	"errors"
	"flag"
	"io"

	"with-cloud-manager/app/delivery"
)

func staticPackageCommand(args []string, dst io.Writer) error {
	options := flag.NewFlagSet("static-pack", flag.ContinueOnError)
	source := options.String("source", "", "dedicated directory with static site files")
	image := options.String("base-image", "", "trusted Node.js base image pinned by SHA-256")
	if err := options.Parse(args); err != nil {
		return err
	}
	if options.NArg() != 0 {
		return errors.New("unexpected positional argument")
	}
	return delivery.PackStaticSite(*source, *image, dst)
}
