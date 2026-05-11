package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	konnectsdk "github.com/Kong/sdk-konnect-go"
	kkcomponents "github.com/Kong/sdk-konnect-go/models/components"
	kkoperations "github.com/Kong/sdk-konnect-go/models/operations"
	"github.com/kong/kongctl/pkg/sdk"
	"gopkg.in/yaml.v3"
)

type options struct {
	ControlPlaneName string
	APIName          string
	VersionName      string
	ForceServers     stringSliceFlag
	DryRun           bool
}

type syncResult struct {
	ControlPlaneID   string   `json:"control_plane_id,omitempty" yaml:"control_plane_id,omitempty"`
	ControlPlaneName string   `json:"control_plane_name,omitempty" yaml:"control_plane_name,omitempty"`
	APIID            string   `json:"api_id" yaml:"api_id"`
	APIName          string   `json:"api_name" yaml:"api_name"`
	VersionID        string   `json:"version_id" yaml:"version_id"`
	VersionName      string   `json:"version_name" yaml:"version_name"`
	Version          string   `json:"version" yaml:"version"`
	DryRun           bool     `json:"dry_run" yaml:"dry_run"`
	Updated          bool     `json:"updated" yaml:"updated"`
	Changed          bool     `json:"changed" yaml:"changed"`
	Format           string   `json:"format" yaml:"format"`
	Servers          []string `json:"servers" yaml:"servers"`
	Profile          string   `json:"profile" yaml:"profile"`
}

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("server URL cannot be empty")
	}
	*s = append(*s, value)
	return nil
}

type specFormat string

const (
	specFormatJSON specFormat = "json"
	specFormatYAML specFormat = "yaml"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	runtimeCtx, err := sdk.LoadRuntimeContextFromEnv()
	if err != nil {
		return fmt.Errorf("load extension runtime context: %w", err)
	}

	opts, err := parseOptions(runtimeCtx.Args())
	if err != nil {
		return err
	}

	ctx := context.Background()
	konnect, err := runtimeCtx.KonnectSDK(ctx)
	if err != nil {
		return fmt.Errorf("create Konnect SDK client: %w", err)
	}

	api, err := resolveAPIByName(ctx, konnect, opts.APIName)
	if err != nil {
		return err
	}

	controlPlaneID := ""
	controlPlaneName := opts.ControlPlaneName
	servers := append([]string(nil), opts.ForceServers...)
	if len(servers) == 0 {
		controlPlane, err := resolveControlPlaneByName(ctx, konnect, opts.ControlPlaneName)
		if err != nil {
			return err
		}
		controlPlaneID = controlPlane.GetID()
		controlPlaneName = controlPlane.GetName()

		servers, err = proxyURLsToServers(controlPlane.Config.GetProxyUrls())
		if err != nil {
			return fmt.Errorf("read control plane %q proxy URLs: %w", controlPlane.GetName(), err)
		}
	}

	version, err := loadAPIVersion(ctx, konnect, api.GetID(), opts.VersionName)
	if err != nil {
		return err
	}

	if version.GetSpec() == nil {
		return fmt.Errorf("API version %q does not include a spec", version.GetID())
	}
	originalContent := strings.TrimSpace(pointerValue(version.GetSpec().GetContent()))
	if originalContent == "" {
		return fmt.Errorf("API version %q does not include spec content", version.GetID())
	}
	if versionType := version.GetSpec().GetType(); versionType != nil && *versionType != kkcomponents.APIVersionResponseAPISpecTypeOas3 {
		return fmt.Errorf("API version %q has spec type %q; only oas3 is supported", version.GetID(), *versionType)
	}

	rewrittenContent, format, changed, err := rewriteServers(originalContent, servers)
	if err != nil {
		return fmt.Errorf("rewrite OpenAPI servers: %w", err)
	}

	updated := false
	if !opts.DryRun && changed {
		_, err := konnect.APIVersion.UpdateAPIVersion(ctx, kkoperations.UpdateAPIVersionRequest{
			APIID:     api.GetID(),
			VersionID: version.GetID(),
			APIVersion: kkcomponents.APIVersion{
				Version: stringPointer(version.GetVersion()),
				Spec: &kkcomponents.APIVersionSpec{
					Content: stringPointer(rewrittenContent),
				},
			},
		})
		if err != nil {
			return fmt.Errorf("update API version %q: %w", version.GetID(), err)
		}
		updated = true
	}

	result := syncResult{
		ControlPlaneID:   controlPlaneID,
		ControlPlaneName: controlPlaneName,
		APIID:            api.GetID(),
		APIName:          api.GetName(),
		VersionID:        version.GetID(),
		VersionName:      version.GetVersion(),
		Version:          version.GetVersion(),
		DryRun:           opts.DryRun,
		Updated:          updated,
		Changed:          changed,
		Format:           string(format),
		Servers:          servers,
		Profile:          runtimeCtx.Resolved.Profile,
	}

	return runtimeCtx.Output().Render(result, result)
}

func parseOptions(args []string) (options, error) {
	fs := flag.NewFlagSet("sync-oas-servers", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	opts := options{}
	fs.StringVar(&opts.ControlPlaneName, "control-plane-name", "", "control plane name to read proxy_urls from")
	fs.StringVar(&opts.APIName, "api-name", "", "API name whose version should be rewritten")
	fs.StringVar(&opts.VersionName, "version-name", "", "optional API version name; defaults to the API's only version")
	fs.Var(&opts.ForceServers, "force-server", "manually set a server URL; repeat to set multiple servers")
	fs.BoolVar(&opts.DryRun, "dry-run", false, "rewrite but do not upload the updated spec")

	if err := fs.Parse(args); err != nil {
		return options{}, fmt.Errorf("parse flags: %w", err)
	}
	if fs.NArg() != 0 {
		return options{}, fmt.Errorf("unexpected positional arguments: %s", strings.Join(fs.Args(), " "))
	}
	if strings.TrimSpace(opts.APIName) == "" {
		return options{}, fmt.Errorf("--api-name is required")
	}
	if len(opts.ForceServers) == 0 && strings.TrimSpace(opts.ControlPlaneName) == "" {
		return options{}, fmt.Errorf("--control-plane-name is required unless --force-server is set")
	}

	return opts, nil
}

func loadAPIVersion(ctx context.Context, konnect *konnectsdk.SDK, apiID string, versionName string) (*kkcomponents.APIVersionResponse, error) {
	pageSize := int64(2)
	res, err := konnect.APIVersion.ListAPIVersions(ctx, kkoperations.ListAPIVersionsRequest{
		APIID:    apiID,
		PageSize: &pageSize,
	})
	if err != nil {
		return nil, fmt.Errorf("list API versions for API %q: %w", apiID, err)
	}
	list := res.GetListAPIVersionResponse()
	if list == nil {
		return nil, fmt.Errorf("API %q version list response was empty", apiID)
	}

	versions := list.GetData()
	if versionName != "" {
		matched := make([]kkcomponents.ListAPIVersionResponseAPIVersionSummary, 0, len(versions))
		for _, version := range versions {
			if version.GetVersion() == versionName {
				matched = append(matched, version)
			}
		}
		switch len(matched) {
		case 0:
			return nil, fmt.Errorf("API %q has no version named %q", apiID, versionName)
		case 1:
			versionID := matched[0].GetID()
			fetchRes, err := konnect.APIVersion.FetchAPIVersion(ctx, apiID, versionID)
			if err != nil {
				return nil, fmt.Errorf("fetch API version %q (%s): %w", versionName, versionID, err)
			}
			version := fetchRes.GetAPIVersionResponse()
			if version == nil {
				return nil, fmt.Errorf("API version %q (%s) response did not include a version", versionName, versionID)
			}
			return version, nil
		default:
			ids := make([]string, 0, len(matched))
			for _, version := range matched {
				ids = append(ids, version.GetID())
			}
			sort.Strings(ids)
			return nil, fmt.Errorf("API version name %q matched %d versions (%s)", versionName, len(matched), strings.Join(ids, ", "))
		}
	}

	switch len(versions) {
	case 0:
		return nil, fmt.Errorf("API %q has no versions", apiID)
	case 1:
		versionID := versions[0].GetID()
		fetchRes, err := konnect.APIVersion.FetchAPIVersion(ctx, apiID, versionID)
		if err != nil {
			return nil, fmt.Errorf("fetch API version %q: %w", versionID, err)
		}
		version := fetchRes.GetAPIVersionResponse()
		if version == nil {
			return nil, fmt.Errorf("API version %q response did not include a version", versionID)
		}
		return version, nil
	default:
		ids := make([]string, 0, len(versions))
		for _, version := range versions {
			ids = append(ids, fmt.Sprintf("%s (%s)", version.GetVersion(), version.GetID()))
		}
		sort.Strings(ids)
		return nil, fmt.Errorf("API %q has %d versions; pass --version-name explicitly (%s)", apiID, len(versions), strings.Join(ids, ", "))
	}
}

func resolveControlPlaneByName(ctx context.Context, konnect *konnectsdk.SDK, name string) (*kkcomponents.ControlPlane, error) {
	pageSize := int64(2)
	res, err := konnect.ControlPlanes.ListControlPlanes(ctx, kkoperations.ListControlPlanesRequest{
		PageSize: &pageSize,
		Filter: &kkcomponents.ControlPlaneFilterParameters{
			Name: &kkcomponents.ControlPlaneFilterParametersName{Eq: stringPointer(name)},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("list control planes named %q: %w", name, err)
	}
	list := res.GetListControlPlanesResponse()
	if list == nil {
		return nil, fmt.Errorf("control plane lookup for %q returned no response data", name)
	}
	matched := list.GetData()
	switch len(matched) {
	case 0:
		return nil, fmt.Errorf("control plane %q was not found", name)
	case 1:
		return &matched[0], nil
	default:
		ids := make([]string, 0, len(matched))
		for _, item := range matched {
			ids = append(ids, item.GetID())
		}
		sort.Strings(ids)
		return nil, fmt.Errorf("control plane name %q matched %d control planes (%s)", name, len(matched), strings.Join(ids, ", "))
	}
}

func resolveAPIByName(ctx context.Context, konnect *konnectsdk.SDK, name string) (*kkcomponents.APIResponseSchema, error) {
	pageSize := int64(2)
	res, err := konnect.API.ListApis(ctx, kkoperations.ListApisRequest{
		PageSize: &pageSize,
		Filter: &kkcomponents.APIFilterParameters{
			Name: &kkcomponents.StringFieldFilter{Eq: stringPointer(name)},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("list APIs named %q: %w", name, err)
	}
	list := res.GetListAPIResponse()
	if list == nil {
		return nil, fmt.Errorf("API lookup for %q returned no response data", name)
	}
	matched := list.GetData()
	switch len(matched) {
	case 0:
		return nil, fmt.Errorf("API %q was not found", name)
	case 1:
		return &matched[0], nil
	default:
		ids := make([]string, 0, len(matched))
		for _, item := range matched {
			ids = append(ids, item.GetID())
		}
		sort.Strings(ids)
		return nil, fmt.Errorf("API name %q matched %d APIs (%s)", name, len(matched), strings.Join(ids, ", "))
	}
}

func proxyURLsToServers(proxyURLs []kkcomponents.ProxyURL) ([]string, error) {
	if len(proxyURLs) == 0 {
		return nil, errors.New("control plane does not expose any proxy_urls")
	}

	servers := make([]string, 0, len(proxyURLs))
	seen := map[string]struct{}{}
	for _, proxyURL := range proxyURLs {
		protocol := strings.TrimSpace(proxyURL.GetProtocol())
		host := strings.TrimSpace(proxyURL.GetHost())
		port := proxyURL.GetPort()
		if protocol == "" || host == "" || port == 0 {
			return nil, fmt.Errorf("proxy_urls entry must include protocol, host, and port")
		}

		serverURL := fmt.Sprintf("%s://%s:%d", protocol, host, port)
		if _, ok := seen[serverURL]; ok {
			continue
		}
		seen[serverURL] = struct{}{}
		servers = append(servers, serverURL)
	}

	if len(servers) == 0 {
		return nil, errors.New("control plane proxy_urls did not contain any usable URLs")
	}

	return servers, nil
}

func rewriteServers(content string, servers []string) (string, specFormat, bool, error) {
	format := detectSpecFormat(content)
	if format == specFormatJSON {
		rewritten, changed, err := rewriteJSONServers(content, servers)
		return rewritten, format, changed, err
	}

	rewritten, changed, err := rewriteYAMLServers(content, servers)
	return rewritten, format, changed, err
}

func detectSpecFormat(content string) specFormat {
	trimmed := strings.TrimSpace(content)
	if strings.HasPrefix(trimmed, "{") {
		return specFormatJSON
	}
	return specFormatYAML
}

func rewriteJSONServers(content string, servers []string) (string, bool, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(content), &doc); err != nil {
		return "", false, fmt.Errorf("parse JSON OpenAPI spec: %w", err)
	}
	if err := validateOpenAPI3Document(stringValue(doc["openapi"]), stringValue(doc["swagger"])); err != nil {
		return "", false, err
	}

	current := normalizeServers(doc["servers"])
	if equalStringSlices(current, servers) {
		return content, false, nil
	}

	doc["servers"] = buildServerObjects(servers)

	encoded, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", false, fmt.Errorf("encode rewritten JSON OpenAPI spec: %w", err)
	}
	return string(encoded) + "\n", true, nil
}

func rewriteYAMLServers(content string, servers []string) (string, bool, error) {
	var root yaml.Node
	if err := yaml.Unmarshal([]byte(content), &root); err != nil {
		return "", false, fmt.Errorf("parse YAML OpenAPI spec: %w", err)
	}

	doc := firstContentNode(&root)
	if doc == nil || doc.Kind != yaml.MappingNode {
		return "", false, errors.New("OpenAPI document root must be a mapping")
	}
	if err := validateOpenAPI3Document(mappingStringValue(doc, "openapi"), mappingStringValue(doc, "swagger")); err != nil {
		return "", false, err
	}

	current := normalizeServers(nodeValueForKey(doc, "servers"))
	if equalStringSlices(current, servers) {
		return content, false, nil
	}

	setMappingValue(doc, "servers", buildYAMLServersNode(servers))

	var builder strings.Builder
	encoder := yaml.NewEncoder(&builder)
	encoder.SetIndent(2)
	if err := encoder.Encode(&root); err != nil {
		return "", false, fmt.Errorf("encode rewritten YAML OpenAPI spec: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return "", false, fmt.Errorf("finalize rewritten YAML OpenAPI spec: %w", err)
	}
	return builder.String(), true, nil
}

func validateOpenAPI3Document(openapi string, swagger string) error {
	if strings.TrimSpace(openapi) == "" && strings.TrimSpace(swagger) != "" {
		return fmt.Errorf("spec swagger field %q is not supported; only OpenAPI 3.x is supported", swagger)
	}
	if strings.TrimSpace(openapi) == "" {
		return errors.New("spec does not include an openapi field")
	}
	if !strings.HasPrefix(strings.TrimSpace(openapi), "3.") {
		return fmt.Errorf("spec openapi field %q is not supported; only OpenAPI 3.x is supported", openapi)
	}
	return nil
}

func buildServerObjects(servers []string) []map[string]string {
	objects := make([]map[string]string, 0, len(servers))
	for _, server := range servers {
		objects = append(objects, map[string]string{"url": server})
	}
	return objects
}

func buildYAMLServersNode(servers []string) *yaml.Node {
	sequence := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, server := range servers {
		sequence.Content = append(sequence.Content, &yaml.Node{
			Kind: yaml.MappingNode,
			Tag:  "!!map",
			Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "url"},
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: server},
			},
		})
	}
	return sequence
}

func firstContentNode(root *yaml.Node) *yaml.Node {
	if root == nil {
		return nil
	}
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		return root.Content[0]
	}
	return root
}

func mappingStringValue(node *yaml.Node, key string) string {
	value := nodeValueForKey(node, key)
	if value == nil || value.Kind != yaml.ScalarNode {
		return ""
	}
	return value.Value
}

func nodeValueForKey(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func setMappingValue(node *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			node.Content[i+1] = value
			return
		}
	}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key},
		value,
	)
}

func normalizeServers(value any) []string {
	switch typed := value.(type) {
	case []any:
		servers := make([]string, 0, len(typed))
		for _, item := range typed {
			itemMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			url := stringValue(itemMap["url"])
			if strings.TrimSpace(url) != "" {
				servers = append(servers, url)
			}
		}
		return servers
	case *yaml.Node:
		if typed.Kind != yaml.SequenceNode {
			return nil
		}
		servers := make([]string, 0, len(typed.Content))
		for _, item := range typed.Content {
			url := mappingStringValue(item, "url")
			if strings.TrimSpace(url) != "" {
				servers = append(servers, url)
			}
		}
		return servers
	default:
		return nil
	}
}

func equalStringSlices(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func stringValue(value any) string {
	stringValue, _ := value.(string)
	return stringValue
}

func pointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func stringPointer(value string) *string {
	return &value
}
