package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"path"
	"strings"

	domainnode "omniflow-go/internal/domain/node"
)

func validateNodeSelector(fs *flag.FlagSet, nodeID uint64, nodePath string) error {
	return validateIDOrPath(fs, "node-id", nodeID, "path", nodePath)
}

func validateIDOrPath(fs *flag.FlagSet, idFlag string, id uint64, pathFlag, value string) error {
	var targets int
	fs.Visit(func(f *flag.Flag) {
		if f.Name == idFlag || f.Name == pathFlag {
			targets++
		}
	})
	if targets != 1 || (id == 0 && strings.TrimSpace(value) == "") {
		return fmt.Errorf("specify exactly one of --%s and --%s", idFlag, pathFlag)
	}
	return nil
}

// 逐段查询当前目录的精确名称，用元数据的显示路径区分主体名相同、后缀不同的文件。
func (c *Client) resolveNodeDisplayPath(ctx context.Context, libraryID uint64, raw string, targetType domainnode.Type) (uint64, error) {
	_, segments, err := normalizeNodePath(raw)
	if err != nil {
		return 0, err
	}
	if len(segments) == 0 {
		if targetType == domainnode.TypeFile {
			return 0, errors.New("--path must identify a file")
		}
		page, err := c.BrowseMetadata(ctx, MetadataQueryRequest{MetadataQuery: domainnode.MetadataQuery{
			Mode: "root", LibraryID: libraryID,
		}})
		if err != nil {
			return 0, err
		}
		if page.Root.ID == 0 {
			return 0, errors.New("library root not found")
		}
		return page.Root.ID, nil
	}
	var parentID uint64
	var prefix string
	for i, name := range segments {
		prefix += "/" + name
		req := MetadataQueryRequest{MetadataQuery: domainnode.MetadataQuery{
			Mode: "children", LibraryID: libraryID, ParentID: parentID, Names: []string{name}, NodeType: domainnode.TypeDirectory,
		}}
		if i == len(segments)-1 {
			req.NodeType = targetType
			if stem := strings.TrimSuffix(name, path.Ext(name)); stem != name && stem != "" {
				req.Names = append(req.Names, stem)
			}
		}
		var matchID uint64
		for {
			page, err := c.BrowseMetadata(ctx, req)
			if err != nil {
				return 0, err
			}
			for _, entry := range page.Entries {
				if entry.Path == prefix {
					if matchID != 0 {
						return 0, fmt.Errorf("ambiguous display path at %q, use --node-id", prefix)
					}
					matchID = entry.ID
				}
			}
			if !page.HasMore {
				break
			}
			if page.NextCursor == "" || page.NextCursor == req.Cursor {
				return 0, errors.New("invalid metadata pagination cursor")
			}
			req.Cursor = page.NextCursor
		}
		if matchID == 0 {
			return 0, fmt.Errorf("node not found at %q", prefix)
		}
		parentID = matchID
	}
	return parentID, nil
}
