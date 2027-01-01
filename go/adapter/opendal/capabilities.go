package opendal

import (
	od "github.com/apache/opendal/bindings/go"
	"github.com/storage-kit/storage-kit/go/storagekit"
)

func declaredIntersectProbed(provider string, c *od.Capability) storagekit.Capabilities {
	probed := map[storagekit.Capability]bool{
		storagekit.CapStat:             c.Stat(),
		storagekit.CapRead:             c.Read(),
		storagekit.CapReadRange:        c.Read(),
		storagekit.CapWrite:            c.Write(),
		storagekit.CapWriteEmpty:       c.WriteCanEmpty(),
		storagekit.CapWriteStream:      c.Write(),
		storagekit.CapWriteMultipart:   c.WriteCanMulti(),
		storagekit.CapList:             c.List(),
		storagekit.CapListRecursive:    c.ListWithRecursive(),
		storagekit.CapCopy:             c.Copy(),
		storagekit.CapDelete:           c.Delete(),
		storagekit.CapPresignGet:       c.PresignRead(),
		storagekit.CapPresignPut:       c.PresignWrite(),
		storagekit.CapWriteIfNotExists: c.WriteWithIfNotExists(),
		storagekit.CapUserMetadata:     c.WriteWithUserMetadata(),
		storagekit.CapChecksum:         c.WriteWithChecksum(),
		storagekit.CapAdminLifecycle:   false,
		storagekit.CapAdminCORS:        false,
	}
	cp := storagekit.NewCapabilities(provider, providerSchemes[provider], "probed", probed)
	if n := c.WriteMultiMinSize(); n > 0 {
		cp.MinPart = int64(n)
	}
	if n := c.WriteMultiMaxSize(); n > 0 {
		cp.MaxPart = int64(n)
	}
	if n := c.DeleteMaxSize(); n > 0 {
		cp.DeleteMaxSize = int(n)
	}
	return storagekit.DeclaredCapabilities(provider).Intersect(cp)
}
