//go:build !darwin

package server

func fillDarwinMachineHealth(*sshMachineHealth, []machineProcess) {}
