# Database Architecture & Enhancement Plan

## Executive Summary

This document outlines the comprehensive database architecture enhancement plan for Shelly Manager, including database abstraction and backup/restore capabilities. The current SQLite-based implementation will be enhanced with multi-database support and robust backup strategies.

## Current State Analysis

### Database Implementation Status: ✅ **Good Foundation**

**Technology Stack**:
- **Database**: SQLite with file-based storage
- **ORM**: GORM v2 with auto-migration
- **Location**: `internal/database/database.go`
- **Pattern**: Repository/Manager pattern

**Strengths**:
- Clean separation of concerns
- Proper error handling and logging
- Performance instrumentation with timing metrics
- Write permissions validation
- Graceful connection management

**Limitations**:
1. **Tight Coupling**: Direct dependency on SQLite driver
2. **No Interface Abstraction**: Concrete implementation without abstraction layer
3. **Limited Scalability**: AutoMigrate doesn't scale for complex production scenarios
4. **No Transaction Management**: Missing explicit transaction support
5. **No Bulk Operations**: Lacks optimized bulk insert/update capabilities

## Data Classification & Recovery Strategy

### Data Categories by Origin and Criticality

#### 1. Device Registry Data 🔴 **CRITICAL**
- **Source**: Shelly device discovery and registration
- **Tables**: `devices`
- **Criticality**: HIGH - Core operational data
- **Recovery Impact**: Major - Loss requires full network rediscovery and device reconfiguration
- **Backup Priority**: Real-time
- **Estimated Size**: Small-Medium (~1-10K records)

#### 2. Configuration Management Data 🔴 **CRITICAL**
- **Source**: User-created templates, imported device configurations
- **Tables**: `config_templates`, `device_configs`, `config_history`
- **Criticality**: CRITICAL - Contains all device configurations and templates
- **Recovery Impact**: Severe - Loss means manual reconfiguration of all devices
- **Backup Priority**: Real-time with versioning
- **Estimated Size**: Medium (grows with configuration changes)

#### 3. Notification System Data 🟡 **IMPORTANT**
- **Source**: User configuration for alerts and notifications
- **Tables**: `notification_channels`, `notification_rules`, `notification_history`, `notification_templates`
- **Criticality**: MEDIUM - Can be recreated but time-consuming
- **Recovery Impact**: Moderate - Notification setup must be redone
- **Backup Priority**: Daily
- **Estimated Size**: Small

#### 4. Resolution & Drift Management 🟢 **OPERATIONAL**
- **Source**: System-generated policies and resolution tracking
- **Tables**: `resolution_policies`, `resolution_requests`, `resolution_history`, `resolution_schedules`, `resolution_metrics`
- **Criticality**: LOW-MEDIUM - Historical and analytical data
- **Recovery Impact**: Low - Can be regenerated from current device states
- **Backup Priority**: Weekly
- **Estimated Size**: Large (continuous growth)

#### 5. Analytics & Reporting Data 🔵 **INFORMATIONAL**
- **Source**: System analytics and historical reporting
- **Tables**: `drift_detection_schedules`, `drift_detection_runs`, `drift_reports`, `drift_trends`
- **Criticality**: LOW - Historical analytics data
- **Recovery Impact**: Minimal - Can be regenerated over time
- **Backup Priority**: Monthly
- **Estimated Size**: Very Large (historical accumulation)

## Database Abstraction Layer Architecture

### Interface Design

```go
// internal/database/provider/interface.go
type DatabaseProvider interface {
    // Connection Management
    Connect(config DatabaseConfig) error
    Close() error
    Ping() error
    
    // Schema Management
    Migrate(models ...interface{}) error
    DropTables(models ...interface{}) error
    
    // Transaction Management
    BeginTransaction() (Transaction, error)
    
    // Performance & Monitoring
    GetStats() DatabaseStats
    SetLogger(logger Logger)
}

type Transaction interface {
    GetDB() *gorm.DB
    Commit() error
    Rollback() error
}

type DatabaseConfig struct {
    Provider string            // "sqlite", "postgres", "mysql"
    DSN      string            // Data Source Name
    Options  map[string]string // Provider-specific options
}
```

### Provider Implementations

#### SQLite Provider (Current)
```go
type SQLiteProvider struct {
    db     *gorm.DB
    config SQLiteConfig
}

type SQLiteConfig struct {
    Path            string
    WALMode         bool
    ForeignKeys     bool
    JournalMode     string
    Synchronous     string
    CacheSize       int
    BusyTimeout     time.Duration
}
```

#### PostgreSQL Provider (Future)
```go
type PostgreSQLProvider struct {
    db     *gorm.DB
    config PostgreSQLConfig
}

type PostgreSQLConfig struct {
    Host            string
    Port            int
    Database        string
    Username        string
    Password        string
    SSLMode         string
    MaxOpenConns    int
    MaxIdleConns    int
    ConnMaxLifetime time.Duration
}
```

#### MySQL Provider (Future)
```go
type MySQLProvider struct {
    db     *gorm.DB
    config MySQLConfig
}

type MySQLConfig struct {
    Host            string
    Port            int
    Database        string
    Username        string
    Password        string
    Charset         string
    ParseTime       bool
    MaxOpenConns    int
    MaxIdleConns    int
    ConnMaxLifetime time.Duration
}
```

## Backup & Restore System Architecture

### Backup Strategy Implementation

#### Full Backup
- Complete database export
- All tables included
- Suitable for disaster recovery
- Recommended frequency: Weekly

#### Incremental Backup
- Only changed records since last backup
- Requires change tracking
- Faster backup process
- Recommended frequency: Daily

#### Differential Backup
- All changes since last full backup
- Balance between full and incremental
- Good for medium-term recovery
- Recommended frequency: Daily (alternate with incremental)

### Restore Process

```go
type RestoreOptions struct {
    ArchivePath        string
    TargetDatabase     DatabaseConfig
    VerifyIntegrity    bool
    PreserveExisting   bool
    SelectiveTables    []string
    DryRun            bool
}

type RestoreResult struct {
    Success           bool
    TablesRestored    []string
    RecordsRestored   int
    Errors            []error
    Warnings          []string
    Duration          time.Duration
}
```

## Export & Import

The export plugin system that this plan described is gone. What an admin can export and import is
in [Export and Import](../guides/export-import-system.md).

## Implementation Roadmap

### Phase 1: Database Abstraction Foundation (2-3 weeks)

**Week 1: Core Abstraction**
- [ ] Create `internal/database/provider/` package structure
- [ ] Define `DatabaseProvider` interface
- [ ] Implement `SQLiteProvider` (refactor existing code)
- [ ] Add provider factory pattern
- [ ] Update configuration system for provider selection

**Week 2: Enhanced SQLite Support**
- [ ] Add advanced SQLite configuration options
- [ ] Implement transaction management
- [ ] Add connection pooling support
- [ ] Create performance monitoring hooks
- [ ] Add bulk operation support

**Week 3: Testing & Validation**
- [ ] Comprehensive unit tests for abstraction layer
- [ ] Integration tests with existing functionality
- [ ] Performance benchmarking
- [ ] Migration testing
- [ ] Documentation updates

### Phase 2: PostgreSQL Support (2-3 weeks)

**Week 1: PostgreSQL Provider**
- [ ] Implement `PostgreSQLProvider`
- [ ] Add PostgreSQL-specific configuration
- [ ] Database connection management
- [ ] Schema migration support

**Week 2: Feature Parity**
- [ ] Ensure all operations work with PostgreSQL
- [ ] Performance optimization
- [ ] Connection pooling implementation
- [ ] Transaction support validation

**Week 3: Testing & Documentation**
- [ ] PostgreSQL integration tests
- [ ] Performance comparison with SQLite
- [ ] Migration guide from SQLite to PostgreSQL
- [ ] Configuration examples and best practices

### Phase 3: Backup & Restore System (3-4 weeks)

**Week 1: Core Backup Infrastructure**
- [ ] Create `internal/backup/` package
- [ ] Implement serialization engine
- [ ] Add compression and encryption support

**Week 2: Backup Operations**
- [ ] Full backup implementation
- [ ] Incremental backup with change tracking
- [ ] Differential backup support
- [ ] Backup scheduling system

**Week 3: Restore Operations**
- [ ] Archive validation and integrity checking
- [ ] Selective restore functionality
- [ ] Conflict resolution strategies
- [ ] Rollback capabilities

**Week 4: CLI & API Integration**
- [ ] CLI commands for backup/restore
- [ ] REST API endpoints
- [ ] Web UI integration
- [ ] Automated testing and validation

### Phase 4: Advanced Features (2-3 weeks)

**Week 1: MySQL Support**
- [ ] Implement `MySQLProvider`
- [ ] Performance optimization
- [ ] Feature parity validation

**Week 2: Production Features**
- [ ] High availability configurations
- [ ] Load balancing support
- [ ] Monitoring and alerting integration
- [ ] Performance optimization and tuning

## Risk Assessment & Mitigation

### Technical Risks

1. **Database Migration Complexity**
   - **Risk**: Data loss during provider migration
   - **Mitigation**: Comprehensive backup before migration, rollback procedures, extensive testing

2. **Performance Impact**
   - **Risk**: Abstraction layer overhead
   - **Mitigation**: Performance benchmarking, optimization, caching strategies

### Operational Risks

1. **Backward Compatibility**
   - **Risk**: Breaking existing installations
   - **Mitigation**: Gradual migration path, compatibility testing, versioned APIs

2. **Complexity Growth**
   - **Risk**: System becoming too complex
   - **Mitigation**: Clear documentation, modular design, optional features

## Success Metrics

### Technical Metrics
- Database operation performance (target: <5% overhead)
- Backup/restore speed (target: <10 minutes for typical datasets)

### Operational Metrics
- Migration success rate (target: 100% with proper procedures)
- Backup reliability (target: 99.9% success rate)
- System uptime during migrations (target: >95%)

### User Experience Metrics
- Configuration complexity reduction (target: 50% fewer manual steps)
- Time to recovery from backup (target: <1 hour)
- Learning curve for new features (target: <2 hours for power users)

## Conclusion

This architecture enhancement provides Shelly Manager with enterprise-grade database capabilities while maintaining the simplicity and reliability of the current system. The modular design allows for gradual implementation and provides flexibility for future growth and integration requirements.


---

**Document Version**: 1.0  
**Last Updated**: 2024-01-19  
**Next Review**: 2024-04-19  
**Owner**: Shelly Manager Development Team
<!-- Migration notes removed for greenfield setup: schema indexes are applied via AutoMigrate on new DBs. -->
