package delivery

import (
	"context"
	"errors"
	"os"
	"time"
)

func lockDeliveryDirectory(ctx context.Context, location string, invalid error) (*os.Root, *os.File, error) {
	if err := privateDirectory(location); err != nil {
		return nil, nil, err
	}
	root, err := os.OpenRoot(location)
	if err != nil {
		return nil, nil, err
	}
	file, err := root.Open(".")
	if err != nil {
		return nil, nil, errors.Join(err, root.Close())
	}
	info, statErr := file.Stat()
	current, pathErr := os.Lstat(location)
	if statErr != nil || pathErr != nil || !os.SameFile(info, current) || current.Mode().Perm()&0077 != 0 {
		return nil, nil, errors.Join(invalid, file.Close(), root.Close())
	}
	if err := waitForDeliveryLock(ctx, file); err != nil {
		return nil, nil, errors.Join(err, file.Close(), root.Close())
	}
	return root, file, nil
}

func lockDeliveryFile(ctx context.Context, root *os.Root, name string, invalidLock error) (*os.File, error) {
	previous, err := root.Lstat(name)
	if err == nil && (!previous.Mode().IsRegular() || previous.Mode().Perm()&0077 != 0) {
		return nil, invalidLock
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	lock, err := root.OpenFile(name, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := lockDeliveryFilePath(ctx, root, lock, name, invalidLock); err != nil {
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

func lockDeliveryFilePath(ctx context.Context, root *os.Root, lock *os.File, name string, invalidLock error) error {
	opened, err := lock.Stat()
	if err != nil || !opened.Mode().IsRegular() || opened.Mode().Perm()&0077 != 0 {
		return invalidLock
	}
	if err := waitForDeliveryLock(ctx, lock); err != nil {
		return err
	}
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(opened, current) {
		return invalidLock
	}
	return nil
}

func waitForDeliveryLock(ctx context.Context, lock *os.File) error {
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	for ctx.Err() == nil {
		held, err := tryDeliveryFileLock(lock)
		if err != nil {
			return err
		}
		if held {
			return nil
		}
		select {
		case <-retry.C:
		case <-ctx.Done():
		}
	}
	return ctx.Err()
}
