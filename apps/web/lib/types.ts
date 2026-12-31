export type Skill={id?:string;name:string;level:string;years:number};
export type SkillSuggestion={name:string;in_cv:boolean;jobs:number};
export type Experience={id?:string;company:string;company_domain:string;title:string;start_date:string;end_date:string;current:boolean;description:string};
export type Project={id?:string;name:string;description:string;url:string;skills:string[]};
export type CompanyExclusion={id?:string;company_name:string;company_domain:string;normalized_name?:string;reason:string};
export type Profile={name:string;given_name:string;family_name:string;email:string;phone:string;location:string;linkedin:string;github:string;portfolio:string;current_title:string;desired_titles:string[];seniority?:string;seniorities:string[];years_experience:number;certifications:string[];languages:string[];salary_expectation:number;rate_expectation:number;currency:string;work_preference:string[];preferred_countries:string[];preferred_timezones:string[];work_authorization:string;notice_period:string;industry_preferences:string[];summary:string;experiences:Experience[];skills:Skill[];projects:Project[]};
export type Filter={id?:string;name:string;active:boolean;included_titles:string[];excluded_title_words:string[];locations:string[];remote_types:string[];min_salary:number;currency:string;employment_types:string[];excluded_industries:string[];required_skills:string[];included_technologies:string[];excluded_technologies:string[];max_age_days:number;reject_eligibility_requirements:boolean;reject_unlisted_languages:boolean;history_mode:"warn"|"company"|"role";history_lookback:"all"|"three_months"|"since";history_since:string;version?:number};
export type HistoryCV={document_id?:string;filename?:string;fingerprint?:string;version_at?:string;state?:"available"|"withdrawn"|"changed"|"deleted"|"unverified";role_family?:string;newer?:{document_id:string;filename:string;role_family?:string;approved:boolean;created_at:string}};
export type HistoryEntry={id:string;job_id?:string;employer:string;title:string;requisition:string;canonical_url?:string;applied_at:string;outcome_at:string;status:string;source:string;evidence_kind:string;evidence_ref:string;relation:"same_role"|"different_role"|"uncertain_role";title_changed:boolean;in_window:boolean;date_unknown:boolean;cv?:HistoryCV;cv_label?:string;outcome_unclear?:boolean};
export type ApplicationHistory={mode:"warn"|"company"|"role";lookback:"all"|"three_months"|"since";cutoff?:string;blocked:boolean;entries:HistoryEntry[]};
export type Job={id:string;slug?:string;title:string;company:string;company_normalized:string;company_domain:string;location:string;remote_type:string;salary_min:number;salary_max:number;currency:string;employment_type:string;industry:string;description:string;apply_url:string;posted_at?:string;created_at:string;source_id?:string;source_name?:string;source_provider?:string;external_id?:string;discovered_at?:string;referral_partner?:string;referral_disclosure?:string;closed_at?:string;closed_reason?:string;closed_by_listing?:boolean;last_checked_at?:string;verified_at?:string;check_problem?:string;employer_url?:string;application_history?:ApplicationHistory;applied_here?:boolean};
export type Match={rejected:boolean;rejection_reasons:string[];warnings:string[];score:number;reasons:string[];matched_skills:string[];missing_skills:string[];red_flags:string[];breakdown:Record<string,number>};
export type ExtractedSkills={skills:string[];quote:string};
export type ExtractedConstraint={kind:string;value:string;hard:boolean;quote:string};
export type Extraction={required:ExtractedSkills[]|null;nice_to_have:ExtractedSkills[]|null;stack:ExtractedSkills[]|null;seniority:{level:string;quote:string|null};min_years:number|null;constraints:ExtractedConstraint[]|null;dropped?:number;seniority_dropped?:boolean};
export type JobMatch={job:Job;match:Match;match_id:string;reported?:boolean;earlier_application?:string;earlier_closures?:JobClosure[];other_listings?:{id:string;slug?:string;title:string;company:string;source_name?:string}[];extraction?:Extraction}
export type JobClosure={closed_at:string;reason:string;reopened_at:string}
export type JobReport={closed:boolean;reason?:string;hidden_for_you:boolean;message:string};
export type Application={id:string;job_id:string;status:string;notes:string;created_at:string;updated_at:string;job?:Job};
export type Documents={recruiter_message:string;cover_letter:string;candidate_summary:string;answers:Record<string,string>};
export type FollowUpDraft={id:string;application_id:string;body:string;created_at:string;source?:string};
export type AccountSettings={quiet_application_days:number};
export type DiscoverySettings={enabled:boolean;interval_minutes:number;auto_prepare:boolean;min_score:number;max_jobs_per_run:number;last_run_at?:string;next_run_at?:string;version?:number};
export type DiscoverySource={id?:string;provider:'remotive'|'greenhouse'|'lever'|'ashby'|'smartrecruiters'|'arbeitnow';name:string;identifier:string;search_query:string;excluded_search_query:string;active:boolean;last_crawled_at?:string;last_error?:string;created_at?:string;version?:number};
export type Me={admin:boolean;roles:boolean;agent_tokens:"off"|"read"|"write";email:string;email_verified:boolean;verification_required:boolean};
export type CatalogSummary={last_job_at?:string|null;jobs_last_24h:number;jobs_last_7d:number;open_jobs:number;open_matches:number};
export type DiscoveryRun={id:string;status:string;jobs_seen:number;jobs_added:number;jobs_rejected:number;applications_prepared:number;duplicates_skipped:number;error_message?:string;started_at:string;completed_at?:string};
export type ParsedCV={name:string;email:string;phone:string;location:string;linkedin:string;github:string;portfolio:string;current_title:string;summary:string;years_experience:number|null;skills:Skill[];experiences:Experience[];education:string[];languages:string[];certifications:string[];warnings:string[];text?:string;blockers?:string[];text_layer?:{blockers:string[];keywords:{technology:string;status:'covered'|'missing'|'gap'|'unsupported_present';present:boolean}[]}};
export type TailoredRole={title:string;company:string;period:string;context?:string;bullets:string[]};
export const backupDraftLabel="written by the backup AI model; read it closely";
export type TailoredCV={name:string;headline:string;contact:string[];summary:string;summary_source:'ai'|'ai_backup'|'deterministic';skills:string[];experiences:TailoredRole[];education:string[];certifications:string[];languages:string[];role_family:string;technologies:string[];alignment:number;highlighted:string[]|null;missing:string[]|null};
export type CVLineChange={kind:'kept'|'moved'|'added'|'reworded'|'unsupported'|'dropped';text:string;before?:string;evidence?:{source:'cv'|'profile';text:string}[]};
export type CVVersion={kind:'cv'|'profile';id?:string;label?:string;filename?:string;fingerprint?:string};
export type CVChanges={base:CVVersion;proposed:CVVersion;sections:{title:string;status:'unchanged'|'reordered'|'changed'|'left_out';lines:CVLineChange[]}[];blockers:string[];warnings:string[];stale:string[]};
export type CVDocument={id:string;kind:'base'|'tailored';label?:string;filename:string;format:string;content_type?:string;size_bytes:number;extracted_text?:string;parsed?:ParsedCV&{tailored?:TailoredCV};changes?:CVChanges;role_family?:string;technologies?:string[];approved:boolean;approved_at?:string;parent_id?:string;fingerprint?:string;created_at:string;updated_at:string};
export type CVImportItem={key:string;kind:"field"|"experience"|"skill";name:string;status:"new"|"change"|"similar"|"same";before?:unknown;after:unknown};
export type CVImportReview={fingerprint:string;items:CVImportItem[]};
export type CVImportResult={profile:Profile;imported_fields:string[];added_experiences:number;updated_experiences:number;added_skills:number;updated_skills:number;excluded_employers:string[];skipped_empty_fields:string[]};
export type CVDecision={decision:'base'|'reused'|'generated';reason:string;alignment:number;cv:CVDocument;approved:boolean;highlighted?:string[];missing?:string[];preview?:{summary:string;summary_source:string;skills:string[];experiences:{title:string;company:string;period:string;bullets:string[]}[]}};
export type AnswerScope="global"|"role_family"|"job";
export type AnswerEntry={id:string;question_key:string;question_text:string;answer:string;role_family:string;scope:AnswerScope;job_id?:string;job?:{id:string;slug:string;title:string;company:string};technologies:string[];source:string;approved:boolean;usage_count:number;created_at?:string;updated_at?:string;last_used_at?:string};
export type OutboxAnswer={field:string;label:string;type:string;required:boolean;answer:string;source:string;needs_review:boolean;entry_id?:string;options?:string[];selections?:string[]};
export type OutboxEntry={id:string;job_id:string;application_id?:string;status:'needs_review'|'ready'|'approved'|'sending'|'sent'|'failed'|'cancelled';channel:'ats_form'|'email'|'manual';ats_provider?:string;cv_document_id?:string;cv_decision?:string;cover_letter:string;cover_letter_source:string;form?:Record<string,unknown>;answers:OutboxAnswer[];blockers:string[];notices:string[];needs_review:number;error?:string;created_at:string;updated_at:string;approved_at?:string;sent_at?:string;version:number;job?:Job;cv?:OutboxCV;sent_cv?:SentCV;corrections?:OutboxCorrection[];earlier_application?:string;review?:OutboxReview};
// updated_at names the stored draft as it is, for approving exactly that.
export type OutboxDraft={state:'waiting'|'approved'|'changed';updated_at:string};
// Only an entry read by itself carries its review.
export type OutboxReview={application_status:string;rejected:boolean;refusals:string[];own_answers:string[];drafts:Record<string,OutboxDraft>;may_have_arrived:boolean};
export type OutboxCorrection={id:string;target:'cover_letter'|'answer';field?:string;label?:string;before:string;text:string;selections?:string[];basis:string;proposed_by:'agent'|'user';status:'pending'|'accepted'|'declined'|'replaced';version:number;created_at:string;accepted_at?:string;decided_at?:string};
export type OutboxCV={id:string;label?:string;filename:string;kind:'base'|'tailored';role_family?:string;fingerprint?:string;approved:boolean;alignment?:number;missing?:string[]};
export type TimelineEvent={id:string;kind:string;occurred_at:string;recorded_at:string;actor:''|'user'|'agent'|'sender'|'jobpilot'|'external';certainty:'recorded'|'reported'|'attempted'|'accepted'|'unconfirmed'|'failed';summary:string;detail?:string;correction_id?:string;cv?:{document_id:string;fingerprint:string};evidence_kind?:string};
export type Timeline={events:TimelineEvent[];total:number};
export type SentCV={document_id:string;filename:string;fingerprint:string};
export type BoardSuggestion={provider:string;identifier:string;name:string;note:string;remote_friendly:boolean};
export type DetectedBoard={provider:string;identifier:string;job_id?:string;supported:boolean};
export type AgentToken={id:string;name:string;token_prefix:string;scopes:string[];created_at:string;last_used_at?:string;expires_at?:string;revoked_at?:string};
export type AgentTokenCreated={token:string;agent_token:AgentToken};
export type Invite={id:string;note:string;code_prefix:string;created_at:string;expires_at:string;used_at?:string};
export type InviteCreated={code:string;invite:Invite};
export type PrivacyInfo={operator:string;contact:string;retention:string;backups:string;minimum_age:string;stored:{key:string;description:string}[];recipients:{name:string;receives:string}[];other_recipients:string[]};
export type RegistrationMode="invite"|"open"|"closed";
export type KnownNotificationKind="answer"|"cv"|"outbox"|"handed_back"|"quiet_application";
export type Notification={id:string;kind:string;subject_id:string;title:string;detail:Record<string,unknown>;created_at:string;updated_at:string;resolved_at?:string};
export type NotificationFeed={open:number;items:Notification[];next?:string};

export interface ExternalApplication {
 id:string; external_key:string; employer:string; title?:string; requisition?:string; canonical_url?:string;
 applied_at?:string; outcome_at?:string; status:string; source:string; evidence_ref:string;
 evidence_kind:string; cv_version?:string; imported_at:string;
 outcomes?:ExternalOutcome[]; latest_status:string; latest_outcome_at:string; outcome_unclear:boolean;
}
export interface ExternalOutcome {id:string; event_key:string; status:string; occurred_at?:string; source:string; evidence_ref:string; evidence_kind:string; recorded_at:string}
export interface HistoryPage {items:ExternalApplication[];next:string}

export type ProfileSnapshot={profile:Profile;blacklist:CompanyExclusion[]};
export type ProfileRepairSummary={id:string;status:'pending'|'applied'|'rejected'|'restored';created_at:string;proposed_by:'browser'|'agent'|''};
export type ProfileRepair=ProfileRepairSummary&{source:CVDocument;source_sha256:string;source_fingerprint:string;before_fingerprint:string;applied_fingerprint?:string;before:ProfileSnapshot;after:ProfileSnapshot;changes:{field:string;before:unknown;after:unknown}[];applied_fields?:string[];warnings:string[]};
