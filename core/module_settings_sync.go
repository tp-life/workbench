package core

import (
	"encoding/json"

	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// ModuleSettingsKey / moduleSettingsSecretsKey hold the declarative module settings (SettingsSchema
// values) and their type="secret" values (sealed).
const ModuleSettingsKey = "module_settings_json"

// ModuleSettingsEntity is the preferences entity ID of the module settings.
const ModuleSettingsEntity = "module_settings"

// moduleSettingsPayload is the wire shape: plaintext values always, secrets only with
// sync_credentials on.
type moduleSettingsPayload struct {
	Values     map[string]map[string]any    `json:"values"`
	Secrets    map[string]map[string]string `json:"secrets,omitempty"`
	HasSecrets bool                         `json:"has_secrets,omitempty"`
}

// ModuleSettingsPrefSpec syncs module settings in the preferences module. Without credentials the
// receiving device keeps its own secrets.
func ModuleSettingsPrefSpec(st *store.Store, order int) syncer.PrefEntitySpec {
	return syncer.PrefEntitySpec{
		ID: ModuleSettingsEntity, Label: "模块设置", Order: order,
		Export: func(opts syncer.ExportOpts) (any, bool, error) {
			raw, ok, err := st.GetSetting(ModuleSettingsKey)
			if err != nil || !ok {
				return nil, false, err
			}
			p := moduleSettingsPayload{Values: map[string]map[string]any{}}
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &p.Values); err != nil {
					return nil, false, err
				}
			}
			if opts.IncludeCredentials {
				p.Secrets = map[string]map[string]string{}
				if sraw, ok, _ := st.GetSealedSetting(moduleSettingsSecretsKey); ok && sraw != "" {
					_ = json.Unmarshal([]byte(sraw), &p.Secrets)
				}
				if len(p.Secrets) == 0 {
					p.Secrets = nil
				}
				p.HasSecrets = true
			}
			return p, true, nil
		},
		Apply: func(raw json.RawMessage, opts syncer.ApplyOpts) (bool, error) {
			var p moduleSettingsPayload
			if err := json.Unmarshal(raw, &p); err != nil {
				return false, err
			}
			if p.Values == nil {
				p.Values = map[string]map[string]any{}
			}
			vals, _ := json.Marshal(p.Values)
			if err := st.SyncPutSetting(ModuleSettingsKey, string(vals)); err != nil {
				return false, err
			}
			if opts.IncludeCredentials && p.HasSecrets {
				secrets := p.Secrets
				if secrets == nil {
					secrets = map[string]map[string]string{}
				}
				enc, _ := json.Marshal(secrets)
				if err := st.SyncPutSealedSetting(moduleSettingsSecretsKey, string(enc)); err != nil {
					return false, err
				}
			}
			return true, nil
		},
	}
}
