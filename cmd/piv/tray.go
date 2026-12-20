package main

func runTray(args []string) error {
	opts, err := parseServiceOptions(args)
	if err != nil {
		return err
	}
	return runTrayImpl(opts)
}
