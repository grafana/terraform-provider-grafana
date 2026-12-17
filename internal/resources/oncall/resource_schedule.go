package oncall

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"

	onCallAPI "github.com/grafana/amixr-api-go-client"
	"github.com/grafana/terraform-provider-grafana/v5/internal/common"
	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

var scheduleTypeOptions = []string{
	"ical",
	"calendar",
	"web",
}

func resourceSchedule() *common.Resource {
	schema := &schema.Resource{
		Description: `
* [HTTP API](https://grafana.com/docs/oncall/latest/oncall-api-reference/schedules/)
`,
		CreateContext: withClient[schema.CreateContextFunc](resourceScheduleCreate),
		ReadContext:   withClient[schema.ReadContextFunc](resourceScheduleRead),
		UpdateContext: withClient[schema.UpdateContextFunc](resourceScheduleUpdate),
		DeleteContext: withClient[schema.DeleteContextFunc](resourceScheduleDelete),
		CustomizeDiff: resourceScheduleCustomizeDiff,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},

		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.StringIsNotEmpty,
				Description:  "The schedule's name.",
			},
			"labels": {
				Type:       schema.TypeSet,
				Optional:   true,
				Computed:   true,
				ConfigMode: schema.SchemaConfigModeAttr,
				Elem: &schema.Resource{Schema: map[string]*schema.Schema{
					"key":   {Type: schema.TypeString, Required: true},
					"value": {Type: schema.TypeString, Required: true},
				}},
				Description: "Key and value names of labels assigned to this schedule. Omit labels to preserve existing labels, or set `labels = []` to clear them.",
			},
			"team_id": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "The ID of the OnCall team (using the `grafana_oncall_team` datasource).",
			},
			"type": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validation.StringInSlice(scheduleTypeOptions, false),
				Description:  "The schedule's type. Valid values are `" + strings.Join(scheduleTypeOptions, "`, `") + "`.",
			},
			"time_zone": {
				Type:        schema.TypeString,
				Optional:    true,
				Computed:    true,
				Description: "The schedule's time zone.",
			},
			"ical_url_primary": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "The URL of the external calendar iCal file.",
			},
			"ical_url_overrides": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "The URL of external iCal calendar which override primary events.",
			},
			"enable_web_overrides": {
				Type:        schema.TypeBool,
				Optional:    true,
				Description: "Enable overrides via web UI (it will ignore ical_url_overrides).",
			},
			"slack": {
				Type:     schema.TypeList,
				Optional: true,
				Elem: &schema.Resource{
					Schema: map[string]*schema.Schema{
						"channel_id": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: "Slack channel id. Reminder about schedule shifts will be directed to this channel in Slack.",
						},
						"user_group_id": {
							Type:        schema.TypeString,
							Optional:    true,
							Description: " Slack user group id. Members of user group will be updated when on-call users change.",
						},
					},
				},
				MaxItems:    1,
				Description: "The Slack-specific settings for a schedule.",
			},
			"shifts": {
				Type: schema.TypeSet,
				Elem: &schema.Schema{
					Type: schema.TypeString,
				},
				Optional:    true,
				Description: "The list of ID's of on-call shifts.",
			},
			"notify_oncall_shift_freq": {
				Type:         schema.TypeInt,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.IntBetween(0, 1),
				Description:  "How often to post on-call shift notifications to the schedule's Slack channel. `0` is never and `1` is each shift. `0` also turns off the empty-shift message and the upcoming-shift missing-users warning. Only takes effect when the schedule has a Slack channel. The API default is `1`.",
			},
			"mention_oncall_start": {
				Type:        schema.TypeBool,
				Optional:    true,
				Computed:    true,
				Description: "Whether shift notifications mention the users on-call for the current shift (`true`) or list them without a mention (`false`). Only takes effect when the schedule has a Slack channel. The API default is `true`.",
			},
			"mention_oncall_next": {
				Type:        schema.TypeBool,
				Optional:    true,
				Computed:    true,
				Description: "Whether shift notifications mention the users on-call for the next shift (`true`) or list them without a mention (`false`). Only takes effect when the schedule has a Slack channel. The API default is `false`.",
			},
			"notify_empty_oncall": {
				Type:         schema.TypeInt,
				Optional:     true,
				Computed:     true,
				ValidateFunc: validation.IntBetween(0, 3),
				Description:  "What to post to the schedule's Slack channel when no one is on-call. `0` notifies everyone in the channel, `1` mentions the person from the previous shift, `2` posts a message about the empty shift without mentions and `3` does nothing. `2` and `3` also turn off the upcoming-shift missing-users warning. Only takes effect when the schedule has a Slack channel. The API default is `0`.",
			},
			"enabled_reports": {
				Type:     schema.TypeSet,
				Optional: true,
				Computed: true,
				Elem: &schema.Schema{
					Type:         schema.TypeInt,
					ValidateFunc: validation.IntInSlice([]int{1, 2}),
				},
				ConfigMode:  schema.SchemaConfigModeAttr,
				Description: "The Slack reports to post to the schedule's Slack channel. `1` is the gaps report (periods with no one on-call) and `2` is the empty shifts report (shifts without valid users). Set to `[]` to disable both. Only takes effect when the schedule has a Slack channel. The API default is `[1, 2]`.",
			},
		},
	}

	return common.NewLegacySDKResource(
		common.CategoryOnCall,
		"grafana_oncall_schedule",
		resourceID,
		schema,
	).
		WithLister(oncallListerFunction(listSchedules)).
		WithPreferredResourceNameField("name")
}

func listSchedules(client *onCallAPI.Client, listOptions onCallAPI.ListOptions) (ids []string, nextPage *string, err error) {
	resp, _, err := client.Schedules.ListSchedules(&onCallAPI.ListScheduleOptions{ListOptions: listOptions})
	if err != nil {
		return nil, nil, err
	}
	for _, i := range resp.Schedules {
		if !slices.Contains(scheduleTypeOptions, i.Type) {
			continue
		}
		ids = append(ids, i.ID)
	}
	return ids, resp.Next, nil
}

func resourceScheduleCreate(ctx context.Context, d *schema.ResourceData, client *onCallAPI.Client) diag.Diagnostics {
	nameData := d.Get("name").(string)
	teamIDData := d.Get("team_id").(string)
	typeData := d.Get("type").(string)
	slackData := d.Get("slack").([]any)

	createOptions := &onCallAPI.CreateScheduleOptions{
		Labels: expandLabels(d.Get("labels").(*schema.Set).List()),
		TeamId: teamIDData,
		Name:   nameData,
		Type:   typeData,
		Slack:  expandScheduleSlack(slackData),
	}

	iCalURLPrimaryData, iCalURLPrimaryOk := d.GetOk("ical_url_primary")
	if iCalURLPrimaryOk {
		if typeData == "ical" {
			url := iCalURLPrimaryData.(string)
			createOptions.ICalUrlPrimary = &url
		} else {
			return diag.Errorf("ical_url_primary can not be set with type: %s", typeData)
		}
	}

	iCalURLOverridesData, iCalURLOverridesOk := d.GetOk("ical_url_overrides")
	if iCalURLOverridesOk {
		url := iCalURLOverridesData.(string)
		createOptions.ICalUrlOverrides = &url
	}

	enableWebOverridesData, enableWebOverridesOk := d.GetOk("enable_web_overrides")
	if enableWebOverridesOk {
		enable := enableWebOverridesData.(bool)
		createOptions.EnableWebOverrides = enable
	}

	shiftsData, shiftsOk := d.GetOk("shifts")
	if shiftsOk {
		if isScheduleTypeCalendar(typeData) {
			shiftsDataSlice := common.SetToStringSlice(shiftsData.(*schema.Set))
			createOptions.Shifts = &shiftsDataSlice
		} else {
			return diag.Errorf("shifts can not be set with type: %s", typeData)
		}
	}

	timeZoneData, timeZoneOk := d.GetOk("time_zone")
	if timeZoneOk {
		if isScheduleTypeCalendar(typeData) || isScheduleTypeWeb(typeData) {
			createOptions.TimeZone = timeZoneData.(string)
		} else {
			return diag.Errorf("time_zone can not be set with type: %s", typeData)
		}
	}

	createOptions.NotifyOnCallShiftFreq, createOptions.MentionOnCallStart, createOptions.MentionOnCallNext,
		createOptions.NotifyEmptyOnCall, createOptions.EnabledReports = expandScheduleNotificationSettings(d)

	schedule, _, err := client.Schedules.CreateSchedule(createOptions)
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId(schedule.ID)

	return resourceScheduleRead(ctx, d, client)
}

func resourceScheduleUpdate(ctx context.Context, d *schema.ResourceData, client *onCallAPI.Client) diag.Diagnostics {
	nameData := d.Get("name").(string)
	teamIDData := d.Get("team_id").(string)
	slackData := d.Get("slack").([]any)
	typeData := d.Get("type").(string)

	updateOptions := &onCallAPI.UpdateScheduleOptions{
		Name:   nameData,
		TeamId: teamIDData,
		Slack:  expandScheduleSlack(slackData),
	}

	iCalURLPrimaryData, iCalURLPrimaryOk := d.GetOk("ical_url_primary")
	if iCalURLPrimaryOk {
		if typeData == "ical" {
			url := iCalURLPrimaryData.(string)
			updateOptions.ICalUrlPrimary = &url
		} else {
			return diag.Errorf("ical_url_primary can not be set with type: %s", typeData)
		}
	}

	iCalURLOverridesData, iCalURLOverridesOk := d.GetOk("ical_url_overrides")
	if iCalURLOverridesOk {
		url := iCalURLOverridesData.(string)
		updateOptions.ICalUrlOverrides = &url
	}

	enableWebOverridesData, enableWebOverridesOk := d.GetOk("enable_web_overrides")
	if enableWebOverridesOk {
		enable := enableWebOverridesData.(bool)
		updateOptions.EnableWebOverrides = enable
	}

	timeZoneData, timeZoneOk := d.GetOk("time_zone")
	if timeZoneOk {
		if isScheduleTypeCalendar(typeData) || isScheduleTypeWeb(typeData) {
			updateOptions.TimeZone = timeZoneData.(string)
		} else {
			return diag.Errorf("time_zone can not be set with type: %s", typeData)
		}
	}

	shiftsData, shiftsOk := d.GetOk("shifts")
	if shiftsOk {
		if isScheduleTypeCalendar(typeData) {
			shiftsDataSlice := common.SetToStringSlice(shiftsData.(*schema.Set))
			updateOptions.Shifts = &shiftsDataSlice
		} else {
			return diag.Errorf("shifts can not be set with type: %s", typeData)
		}
	}

	if labelsSetInConfig(d.GetRawConfig(), "labels") && d.HasChange("labels") {
		updateOptions.Labels = onCallAPI.LabelList(expandLabels(d.Get("labels").(*schema.Set).List()))
	}
	updateOptions.NotifyOnCallShiftFreq, updateOptions.MentionOnCallStart, updateOptions.MentionOnCallNext,
		updateOptions.NotifyEmptyOnCall, updateOptions.EnabledReports = expandScheduleNotificationSettings(d)

	schedule, _, err := client.Schedules.UpdateSchedule(d.Id(), updateOptions)
	if err != nil {
		return diag.FromErr(err)
	}

	d.SetId(schedule.ID)

	return resourceScheduleRead(ctx, d, client)
}

func resourceScheduleRead(ctx context.Context, d *schema.ResourceData, client *onCallAPI.Client) diag.Diagnostics {
	options := &onCallAPI.GetScheduleOptions{}
	schedule, r, err := client.Schedules.GetSchedule(d.Id(), options)
	if err != nil {
		if r != nil && r.StatusCode == http.StatusNotFound {
			return common.WarnMissing("schedule", d)
		}
		return diag.FromErr(err)
	}

	if err := d.Set("labels", flattenLabels(schedule.Labels)); err != nil {
		return diag.FromErr(err)
	}
	d.Set("name", schedule.Name)
	d.Set("team_id", schedule.TeamId)
	d.Set("type", schedule.Type)
	d.Set("ical_url_primary", schedule.ICalUrlPrimary)
	d.Set("ical_url_overrides", schedule.ICalUrlOverrides)
	d.Set("enable_web_overrides", schedule.EnableWebOverrides)
	d.Set("slack", flattenScheduleSlack(schedule.Slack))
	if err := flattenScheduleNotificationSettings(d, schedule); err != nil {
		return diag.FromErr(err)
	}

	if isScheduleTypeCalendar(schedule.Type) {
		d.Set("time_zone", schedule.TimeZone)
		d.Set("shifts", schedule.Shifts)
	} else if isScheduleTypeWeb(schedule.Type) {
		d.Set("time_zone", schedule.TimeZone)
	}

	return nil
}

func resourceScheduleDelete(ctx context.Context, d *schema.ResourceData, client *onCallAPI.Client) diag.Diagnostics {
	options := &onCallAPI.DeleteScheduleOptions{}
	_, err := client.Schedules.DeleteSchedule(d.Id(), options)
	return diag.FromErr(err)
}

func flattenScheduleSlack(in *onCallAPI.SlackSchedule) []map[string]any {
	slack := make([]map[string]any, 0, 1)

	out := make(map[string]any)

	if in.ChannelId != nil {
		out["channel_id"] = in.ChannelId
	}

	if in.UserGroupId != nil {
		out["user_group_id"] = in.UserGroupId
	}

	if in.ChannelId != nil || in.UserGroupId != nil {
		slack = append(slack, out)
	}
	return slack
}

func expandScheduleSlack(in []any) *onCallAPI.SlackSchedule {
	slackSchedule := onCallAPI.SlackSchedule{}

	for _, r := range in {
		inputMap := r.(map[string]any)
		if inputMap["channel_id"] != "" {
			channelID := inputMap["channel_id"].(string)
			slackSchedule.ChannelId = &channelID
		}
		if inputMap["user_group_id"] != "" {
			userGroupID := inputMap["user_group_id"].(string)
			slackSchedule.UserGroupId = &userGroupID
		}
	}

	return &slackSchedule
}

// expandScheduleNotificationSettings returns the notification settings set in the
// config. It reads the raw config because 0, false and [] are meaningful values
// that d.GetOk would treat as unset. Attributes left out of the config stay nil,
// so the API keeps its current value or default.
func expandScheduleNotificationSettings(d *schema.ResourceData) (freq *int, mentionStart, mentionNext *bool, notifyEmpty *int, reports *[]int) {
	rawConfig := d.GetRawConfig()

	if labelsSetInConfig(rawConfig, "notify_oncall_shift_freq") {
		v := d.Get("notify_oncall_shift_freq").(int)
		freq = &v
	}
	if labelsSetInConfig(rawConfig, "mention_oncall_start") {
		v := d.Get("mention_oncall_start").(bool)
		mentionStart = &v
	}
	if labelsSetInConfig(rawConfig, "mention_oncall_next") {
		v := d.Get("mention_oncall_next").(bool)
		mentionNext = &v
	}
	if labelsSetInConfig(rawConfig, "notify_empty_oncall") {
		v := d.Get("notify_empty_oncall").(int)
		notifyEmpty = &v
	}
	if labelsSetInConfig(rawConfig, "enabled_reports") {
		v := make([]int, 0)
		for _, r := range d.Get("enabled_reports").(*schema.Set).List() {
			v = append(v, r.(int))
		}
		slices.Sort(v)
		reports = &v
	}

	return freq, mentionStart, mentionNext, notifyEmpty, reports
}

func flattenScheduleNotificationSettings(d *schema.ResourceData, schedule *onCallAPI.Schedule) error {
	if schedule.NotifyOnCallShiftFreq != nil {
		if err := d.Set("notify_oncall_shift_freq", *schedule.NotifyOnCallShiftFreq); err != nil {
			return err
		}
	}
	if schedule.MentionOnCallStart != nil {
		if err := d.Set("mention_oncall_start", *schedule.MentionOnCallStart); err != nil {
			return err
		}
	}
	if schedule.MentionOnCallNext != nil {
		if err := d.Set("mention_oncall_next", *schedule.MentionOnCallNext); err != nil {
			return err
		}
	}
	if schedule.NotifyEmptyOnCall != nil {
		if err := d.Set("notify_empty_oncall", *schedule.NotifyEmptyOnCall); err != nil {
			return err
		}
	}
	if schedule.EnabledReports != nil {
		if err := d.Set("enabled_reports", *schedule.EnabledReports); err != nil {
			return err
		}
	}
	return nil
}

// resourceScheduleCustomizeDiff reports attributes that conflict with the
// schedule's type, so they surface at plan time instead of halfway through an
// apply. Create and Update run the same checks on values that are known only
// once the apply starts.
func resourceScheduleCustomizeDiff(_ context.Context, d *schema.ResourceDiff, _ any) error {
	return validateScheduleConfig(d.GetRawConfig())
}

// validateScheduleConfig reads the raw config, so an attribute that is both
// Optional and Computed, such as time_zone, counts as set only when the config
// itself sets it. Unknown values are skipped, Terraform validates again once
// they are resolved.
func validateScheduleConfig(rawConfig cty.Value) error {
	if rawConfig.IsNull() || !rawConfig.IsKnown() || !rawConfig.Type().IsObjectType() {
		return nil
	}

	scheduleType, ok := knownScheduleAttr(rawConfig, "type")
	if !ok || scheduleType.Type() != cty.String {
		return nil
	}
	typeData := scheduleType.AsString()

	if attrHasElements(rawConfig, "shifts") && !isScheduleTypeCalendar(typeData) {
		return fmt.Errorf("shifts can not be set with type: %s", typeData)
	}

	if _, set := knownScheduleAttr(rawConfig, "ical_url_primary"); set && typeData != "ical" {
		return fmt.Errorf("ical_url_primary can not be set with type: %s", typeData)
	}

	if _, set := knownScheduleAttr(rawConfig, "time_zone"); set && !isScheduleTypeCalendar(typeData) && !isScheduleTypeWeb(typeData) {
		return fmt.Errorf("time_zone can not be set with type: %s", typeData)
	}

	return nil
}

// knownScheduleAttr returns the attribute value and whether it was set in the
// config to something already known.
func knownScheduleAttr(rawConfig cty.Value, attr string) (cty.Value, bool) {
	if !rawConfig.Type().HasAttribute(attr) {
		return cty.NilVal, false
	}

	value := rawConfig.GetAttr(attr)
	if value.IsNull() || !value.IsKnown() {
		return cty.NilVal, false
	}

	return value, true
}

// attrHasElements reports whether a collection attribute was set in the config
// with at least one element. A collection whose length is not known yet is
// skipped, while elements that are individually unknown still count: the
// attribute was set, which is all these checks need.
func attrHasElements(rawConfig cty.Value, attr string) bool {
	value, ok := knownScheduleAttr(rawConfig, attr)
	if !ok {
		return false
	}

	return value.LengthInt() > 0
}

func isScheduleTypeCalendar(t string) bool {
	return t == "calendar"
}

func isScheduleTypeWeb(t string) bool {
	return t == "web"
}
