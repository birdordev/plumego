package kvmapp

import "os"

const kvmStorageWitnessReadFlag = 0

func readKVMStorageWitnessReadback(file *os.File, digest string) ([]byte, error) {
	return readKVMStorageWitnessData(file, digest)
}
