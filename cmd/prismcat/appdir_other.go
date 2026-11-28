//go:build !darwin

package main

func defaultBaseDir() (string, bool, error) { return "", false, nil }

func prepareAppLogging(string, bool) error { return nil }
