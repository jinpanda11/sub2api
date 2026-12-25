package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/dialect"
	"entgo.io/ent/dialect/entsql"
	"entgo.io/ent/schema"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// APIKeyRouteGroup holds the ordered group routing assignments for a smart-routing API key.
type APIKeyRouteGroup struct {
	ent.Schema
}

func (APIKeyRouteGroup) Annotations() []schema.Annotation {
	return []schema.Annotation{
		entsql.Annotation{Table: "api_key_route_groups"},
	}
}

func (APIKeyRouteGroup) Fields() []ent.Field {
	return []ent.Field{
		field.Int64("api_key_id"),
		field.Int64("group_id"),
		// priority 从 0 开始，按升序尝试；0 为主动路由，其余为备用路由。
		field.Int("priority").
			Default(0),
		field.Time("created_at").
			Immutable().
			Default(time.Now).
			SchemaType(map[string]string{dialect.Postgres: "timestamptz"}),
	}
}

func (APIKeyRouteGroup) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("api_key", APIKey.Type).
			Ref("route_groups").
			Unique().
			Required().
			Field("api_key_id"),
		edge.From("group", Group.Type).
			Ref("api_key_route_groups").
			Unique().
			Required().
			Field("group_id"),
	}
}

func (APIKeyRouteGroup) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("api_key_id", "group_id").Unique(),
		index.Fields("api_key_id", "priority"),
		index.Fields("group_id"),
	}
}
