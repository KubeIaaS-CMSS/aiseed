package controller

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"aiseed.ai/aiseed/internal/server/store"
)

func (c *Controller) recoverDirectoryDeletions() error {
	rows, err := c.store.PendingDirectoryDeletions()
	if err != nil {
		return err
	}
	for _, row := range rows {
		c.cacheQ.add("directory/" + strconv.FormatUint(uint64(row.ID), 10))
	}
	return nil
}

// Directory recovery uses the existing independent I/O queue, with one key per
// file. Repeated failures retain the durable fence and retry with bounded delay.
func (c *Controller) reconcileDirectoryDeletion(ctx context.Context, key string) (err error) {
	defer func() {
		if err != nil && ctx.Err() == nil {
			c.cacheQ.addAfter(key, c.retryBackoff)
		}
	}()
	id, err := strconv.ParseUint(strings.TrimPrefix(key, "directory/"), 10, 64)
	if err != nil {
		return err
	}
	tenantID, err := c.store.ModelFileTenantID(uint(id))
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	row, err := c.store.ModelFileByIDForTenant(uint(id), tenantID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !row.HasDirectoryDeletionIntent() {
		return nil
	}
	release, ok := c.store.TryEvictModelFile(store.FileRef{ModelID: row.ModelID, StorageID: row.StorageID, NodeID: row.NodeID})
	if !ok {
		return store.ErrStateChanged
	}
	defer release()
	// API completion may have won while the worker was reading the old row.
	current, err := c.store.ModelFileByIDForTenant(row.ID, tenantID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if current.TransferID != row.TransferID || !current.HasDirectoryDeletionIntent() {
		return store.ErrStateChanged
	}
	caller, ok := c.hub.(nodeCaller)
	if !ok {
		return errors.New("node RPC is not configured")
	}
	operation, err := c.store.DirectoryRemoval(*current)
	if err != nil {
		return err
	}
	_, err = operation.Run(ctx, caller.CallNode)
	return err
}
