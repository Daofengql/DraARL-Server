package gormdb

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// MigrationCheckResult summarizes a read-only pre-deployment schema check.
type MigrationCheckResult struct {
	NeedsMigration bool
	CurrentVersion int
	AppliedVersion int
	Fingerprint    string
	Reasons        []string
}

type schemaFingerprintManifest struct {
	FormatVersion         int                      `json:"format_version"`
	MigrationVersion      int                      `json:"migration_version"`
	LegacyCleanupTables   []string                 `json:"legacy_cleanup_tables"`
	LegacyCleanupColumns  []legacyColumnCleanup    `json:"legacy_cleanup_columns"`
	ExpectedUniqueIndexes []string                 `json:"expected_unique_indexes"`
	Tables                []tableFingerprintSchema `json:"tables"`
}

type legacyColumnCleanup struct {
	Table   string   `json:"table"`
	Columns []string `json:"columns"`
}

type fingerprintKV struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type tableFingerprintSchema struct {
	Table             string                       `json:"table"`
	ModelName         string                       `json:"model_name"`
	Fields            []fieldFingerprintSchema     `json:"fields"`
	Indexes           []indexFingerprintSchema     `json:"indexes"`
	UniqueConstraints []uniqueConstraintSchema     `json:"unique_constraints"`
	CheckConstraints  []checkConstraintSchema      `json:"check_constraints"`
	ForeignKeys       []foreignKeyConstraintSchema `json:"foreign_keys"`
}

type fieldFingerprintSchema struct {
	DBName          string          `json:"db_name"`
	DataType        string          `json:"data_type"`
	GORMDataType    string          `json:"gorm_data_type"`
	Size            int             `json:"size"`
	Precision       int             `json:"precision"`
	Scale           int             `json:"scale"`
	PrimaryKey      bool            `json:"primary_key"`
	AutoIncrement   bool            `json:"auto_increment"`
	NotNull         bool            `json:"not_null"`
	Unique          bool            `json:"unique"`
	UniqueIndex     string          `json:"unique_index"`
	HasDefaultValue bool            `json:"has_default_value"`
	DefaultValue    string          `json:"default_value"`
	Comment         string          `json:"comment"`
	TagSettings     []fingerprintKV `json:"tag_settings"`
}

type indexFingerprintSchema struct {
	Name    string                       `json:"name"`
	Class   string                       `json:"class"`
	Type    string                       `json:"type"`
	Where   string                       `json:"where"`
	Comment string                       `json:"comment"`
	Option  string                       `json:"option"`
	Fields  []indexOptionFingerprintItem `json:"fields"`
}

type indexOptionFingerprintItem struct {
	DBName     string `json:"db_name"`
	Expression string `json:"expression"`
	Sort       string `json:"sort"`
	Collate    string `json:"collate"`
	Length     int    `json:"length"`
	Priority   int    `json:"priority"`
}

type uniqueConstraintSchema struct {
	Name        string `json:"name"`
	FieldDBName string `json:"field_db_name"`
}

type checkConstraintSchema struct {
	Name       string `json:"name"`
	Constraint string `json:"constraint"`
}

type foreignKeyConstraintSchema struct {
	Name        string   `json:"name"`
	Table       string   `json:"table"`
	RefTable    string   `json:"ref_table"`
	ForeignKeys []string `json:"foreign_keys"`
	References  []string `json:"references"`
	OnDelete    string   `json:"on_delete"`
	OnUpdate    string   `json:"on_update"`
}

var legacyCleanupTableNames = []string{
	"client_release_artifacts",
	"client_releases",
}

var legacyCleanupColumnSpecs = []legacyColumnCleanup{
	{
		Table:   "group_members",
		Columns: []string{"device_id", "disable_send", "disable_recv"},
	},
	{
		Table:   "public_groups",
		Columns: []string{"allow_callsign_ssid", "call_sign"},
	},
}

var expectedUniqueIndexSpecs = []string{
	"users:uk_users_callsign(callsign)",
	"devices:idx_owner_ssid(owner_id,ssid)",
	"group_links:uk_group_links_target(target_group_id)",
}

// SchemaFingerprint returns a deterministic offline hash covering
// CurrentMigrationVersion, all managed GORM models, and legacy cleanup rules.
func SchemaFingerprint() (string, error) {
	return schemaFingerprintForModels(CurrentMigrationVersion, coreSchemaModels())
}

func schemaFingerprintForModels(version int, models []schemaModel) (string, error) {
	cacheStore := &sync.Map{}
	namer := schema.NamingStrategy{}
	tables := make([]tableFingerprintSchema, 0, len(models))

	for _, model := range models {
		parsed, err := schema.Parse(model.value, cacheStore, namer)
		if err != nil {
			return "", fmt.Errorf("parse schema for %s: %w", model.name, err)
		}
		tables = append(tables, buildTableFingerprint(model.name, parsed))
	}

	sort.Slice(tables, func(i, j int) bool {
		if tables[i].Table != tables[j].Table {
			return tables[i].Table < tables[j].Table
		}
		return tables[i].ModelName < tables[j].ModelName
	})

	manifest := schemaFingerprintManifest{
		FormatVersion:         1,
		MigrationVersion:      version,
		LegacyCleanupTables:   append([]string(nil), legacyCleanupTableNames...),
		LegacyCleanupColumns:  cloneLegacyCleanupColumns(legacyCleanupColumnSpecs),
		ExpectedUniqueIndexes: append([]string(nil), expectedUniqueIndexSpecs...),
		Tables:                tables,
	}

	encoded, err := json.Marshal(manifest)
	if err != nil {
		return "", fmt.Errorf("marshal schema fingerprint manifest: %w", err)
	}
	sum := sha256.Sum256(encoded)
	return fmt.Sprintf("v%d:%x", version, sum), nil
}

func cloneLegacyCleanupColumns(src []legacyColumnCleanup) []legacyColumnCleanup {
	out := make([]legacyColumnCleanup, len(src))
	for i, spec := range src {
		cols := append([]string(nil), spec.Columns...)
		sort.Strings(cols)
		out[i] = legacyColumnCleanup{
			Table:   spec.Table,
			Columns: cols,
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Table < out[j].Table
	})
	return out
}

func buildTableFingerprint(modelName string, parsed *schema.Schema) tableFingerprintSchema {
	fields := make([]fieldFingerprintSchema, 0, len(parsed.Fields))
	for _, f := range parsed.Fields {
		if f.DBName == "" || f.IgnoreMigration {
			continue
		}
		tagSettings := make([]fingerprintKV, 0, len(f.TagSettings))
		for k, v := range f.TagSettings {
			tagSettings = append(tagSettings, fingerprintKV{Key: k, Value: v})
		}
		sort.Slice(tagSettings, func(i, j int) bool {
			if tagSettings[i].Key != tagSettings[j].Key {
				return tagSettings[i].Key < tagSettings[j].Key
			}
			return tagSettings[i].Value < tagSettings[j].Value
		})
		fields = append(fields, fieldFingerprintSchema{
			DBName:          f.DBName,
			DataType:        string(f.DataType),
			GORMDataType:    string(f.GORMDataType),
			Size:            f.Size,
			Precision:       f.Precision,
			Scale:           f.Scale,
			PrimaryKey:      f.PrimaryKey,
			AutoIncrement:   f.AutoIncrement,
			NotNull:         f.NotNull,
			Unique:          f.Unique,
			UniqueIndex:     f.UniqueIndex,
			HasDefaultValue: f.HasDefaultValue,
			DefaultValue:    f.DefaultValue,
			Comment:         f.Comment,
			TagSettings:     tagSettings,
		})
	}
	sort.Slice(fields, func(i, j int) bool {
		return fields[i].DBName < fields[j].DBName
	})

	parsedIndexes := parsed.ParseIndexes()
	indexes := make([]indexFingerprintSchema, 0, len(parsedIndexes))
	for _, idx := range parsedIndexes {
		opts := make([]indexOptionFingerprintItem, 0, len(idx.Fields))
		for _, opt := range idx.Fields {
			dbName := ""
			if opt.Field != nil {
				dbName = opt.Field.DBName
			}
			opts = append(opts, indexOptionFingerprintItem{
				DBName:     dbName,
				Expression: opt.Expression,
				Sort:       opt.Sort,
				Collate:    opt.Collate,
				Length:     opt.Length,
				Priority:   opt.Priority,
			})
		}
		indexes = append(indexes, indexFingerprintSchema{
			Name:    idx.Name,
			Class:   idx.Class,
			Type:    idx.Type,
			Where:   idx.Where,
			Comment: idx.Comment,
			Option:  idx.Option,
			Fields:  opts,
		})
	}
	sort.Slice(indexes, func(i, j int) bool {
		if indexes[i].Name != indexes[j].Name {
			return indexes[i].Name < indexes[j].Name
		}
		return indexes[i].Class < indexes[j].Class
	})

	uniqueMap := parsed.ParseUniqueConstraints()
	uniqueKeys := make([]string, 0, len(uniqueMap))
	for key := range uniqueMap {
		uniqueKeys = append(uniqueKeys, key)
	}
	sort.Strings(uniqueKeys)
	uniqueConstraints := make([]uniqueConstraintSchema, 0, len(uniqueKeys))
	for _, key := range uniqueKeys {
		uc := uniqueMap[key]
		fieldDBName := ""
		if uc.Field != nil {
			fieldDBName = uc.Field.DBName
		}
		uniqueConstraints = append(uniqueConstraints, uniqueConstraintSchema{
			Name:        uc.Name,
			FieldDBName: fieldDBName,
		})
	}

	checkMap := parsed.ParseCheckConstraints()
	checkKeys := make([]string, 0, len(checkMap))
	for key := range checkMap {
		checkKeys = append(checkKeys, key)
	}
	sort.Strings(checkKeys)
	checkConstraints := make([]checkConstraintSchema, 0, len(checkKeys))
	for _, key := range checkKeys {
		cc := checkMap[key]
		checkConstraints = append(checkConstraints, checkConstraintSchema{
			Name:       cc.Name,
			Constraint: cc.Constraint,
		})
	}

	relNames := make([]string, 0, len(parsed.Relationships.Relations))
	for name := range parsed.Relationships.Relations {
		relNames = append(relNames, name)
	}
	sort.Strings(relNames)
	foreignKeys := make([]foreignKeyConstraintSchema, 0)
	for _, name := range relNames {
		rel := parsed.Relationships.Relations[name]
		if rel == nil {
			continue
		}
		c := rel.ParseConstraint()
		if c == nil {
			continue
		}
		table := ""
		if c.Schema != nil {
			table = c.Schema.Table
		}
		refTable := ""
		if c.ReferenceSchema != nil {
			refTable = c.ReferenceSchema.Table
		}
		fkCols := make([]string, 0, len(c.ForeignKeys))
		for _, fk := range c.ForeignKeys {
			if fk != nil {
				fkCols = append(fkCols, fk.DBName)
			}
		}
		refCols := make([]string, 0, len(c.References))
		for _, ref := range c.References {
			if ref != nil {
				refCols = append(refCols, ref.DBName)
			}
		}
		foreignKeys = append(foreignKeys, foreignKeyConstraintSchema{
			Name:        c.GetName(),
			Table:       table,
			RefTable:    refTable,
			ForeignKeys: fkCols,
			References:  refCols,
			OnDelete:    c.OnDelete,
			OnUpdate:    c.OnUpdate,
		})
	}
	sort.Slice(foreignKeys, func(i, j int) bool {
		if foreignKeys[i].Name != foreignKeys[j].Name {
			return foreignKeys[i].Name < foreignKeys[j].Name
		}
		if foreignKeys[i].Table != foreignKeys[j].Table {
			return foreignKeys[i].Table < foreignKeys[j].Table
		}
		if foreignKeys[i].RefTable != foreignKeys[j].RefTable {
			return foreignKeys[i].RefTable < foreignKeys[j].RefTable
		}
		return strings.Join(foreignKeys[i].ForeignKeys, ",") < strings.Join(foreignKeys[j].ForeignKeys, ",")
	})

	return tableFingerprintSchema{
		Table:             parsed.Table,
		ModelName:         modelName,
		Fields:            fields,
		Indexes:           indexes,
		UniqueConstraints: uniqueConstraints,
		CheckConstraints:  checkConstraints,
		ForeignKeys:       foreignKeys,
	}
}

// CheckMigrationStatus inspects the database without performing any writes,
// DDL, AutoMigrate calls, or advisory locks.
func CheckMigrationStatus() (*MigrationCheckResult, error) {
	return CheckMigrationStatusContext(context.Background())
}

// CheckMigrationStatusContext is the cancellation-aware read-only migration pre-check.
func CheckMigrationStatusContext(ctx context.Context) (*MigrationCheckResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return checkMigrationStatusDB(Get().WithContext(ctx), coreSchemaModels())
}

func checkMigrationStatusDB(db *gorm.DB, models []schemaModel) (*MigrationCheckResult, error) {
	if db == nil {
		return nil, errors.New("check migration status requires database")
	}
	fp, err := schemaFingerprintForModels(CurrentMigrationVersion, models)
	if err != nil {
		return nil, err
	}
	result := &MigrationCheckResult{
		CurrentVersion: CurrentMigrationVersion,
		Fingerprint:    fp,
	}

	ledger, err := inspectMigrationLedgerReadOnly(db)
	if err != nil {
		return nil, err
	}
	result.AppliedVersion = ledger.Version
	if !ledger.HasTable {
		result.NeedsMigration = true
		result.Reasons = append(result.Reasons, "schema_migrations table does not exist")
		return result, nil
	}
	if !ledger.HasStateColumn {
		result.NeedsMigration = true
		result.Reasons = append(result.Reasons, "schema_migrations.state column is missing")
	}
	if ledger.HasRunning {
		result.NeedsMigration = true
		result.Reasons = append(result.Reasons, fmt.Sprintf("migration version(s) %v still in running state", ledger.Running))
	}
	if ledger.Version < CurrentMigrationVersion {
		result.NeedsMigration = true
		result.Reasons = append(result.Reasons, fmt.Sprintf("applied migration version %d is behind current version %d", ledger.Version, CurrentMigrationVersion))
	}

	migrator := db.Migrator()
	for _, tableName := range legacyCleanupTableNames {
		if migrator.HasTable(tableName) {
			result.NeedsMigration = true
			result.Reasons = append(result.Reasons, fmt.Sprintf("legacy table %s still exists", tableName))
		}
	}
	for _, spec := range legacyCleanupColumnSpecs {
		if !migrator.HasTable(spec.Table) {
			continue
		}
		for _, col := range spec.Columns {
			if migrator.HasColumn(spec.Table, col) {
				result.NeedsMigration = true
				result.Reasons = append(result.Reasons, fmt.Sprintf("legacy column %s.%s still exists", spec.Table, col))
			}
		}
	}

	cacheStore := &sync.Map{}
	namer := schema.NamingStrategy{}
	for _, model := range models {
		parsed, parseErr := schema.Parse(model.value, cacheStore, namer)
		if parseErr != nil {
			return nil, fmt.Errorf("parse schema for %s: %w", model.name, parseErr)
		}
		if !migrator.HasTable(model.value) {
			result.NeedsMigration = true
			result.Reasons = append(result.Reasons, fmt.Sprintf("missing table %s", parsed.Table))
			continue
		}
		for _, f := range parsed.Fields {
			if f.DBName == "" || f.IgnoreMigration {
				continue
			}
			if !migrator.HasColumn(model.value, f.DBName) {
				result.NeedsMigration = true
				result.Reasons = append(result.Reasons, fmt.Sprintf("missing column %s.%s", parsed.Table, f.DBName))
			}
		}
	}

	if err := validateDefaultPublicGroupDB(db); err != nil {
		result.NeedsMigration = true
		result.Reasons = append(result.Reasons, fmt.Sprintf("default public group check: %v", err))
	}

	return result, nil
}
