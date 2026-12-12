<script lang="ts" setup>
import { cn } from "#layers/ui/app/lib/utils"
import { extractDocumentTreeElement } from "../sidebar"
import { showRequestErrorToast, showToastMessage } from "../toast"
import { type ListedSubject, useListedSubjects } from "./subject"

const EVERYONE_ROLES: DocumentEveryoneRole[] = ["viewer", "editor", "hidden"]
const GRANT_ROLES: DocumentGrantRole[] = ["viewer", "editor", "admin"]

const props = defineProps<{
	documentId: string
	// a top-level document has no parent to inherit from
	topLevel: boolean
	// the menus have to rise above a sheet
	insideSheet?: boolean
}>()

const { t } = useI18n({ useScope: "global" })
const { fetchAuthSession, fetchOrganization } = useAuthSession()
const { fetchDocumentTree } = useDocumentAPI()
const {
	useFetchDocumentAccessRules,
	updateDocumentAccessRules,
	resetDocumentAccessRules,
} = useDocumentAccessAPI()
const { people, teams, fetchAccessGroups, resolve } = useListedSubjects()
const fetchRules = useFetchDocumentAccessRules(() => props.documentId, true)
const wsState = useWebSocketStateStore()
let unsubWsTreeChange: (() => void) | null | undefined = null

const rules = computed(() => fetchRules.data.value)
// no document up to the top has rules, so only owners can open this one
const unruled = computed(() => rules.value?.sourceDocumentId === null)
const editable = computed(
	() => !!rules.value?.canManage && !rules.value.inherited && !unruled.value,
)
const grants = computed(() => rules.value?.grants ?? [])
const rows = computed(() =>
	grants.value.flatMap((grant) => {
		const subject = resolve([grant.subject])[0]

		return subject ? [{ grant: grant, subject: subject }] : []
	}),
)
const candidates = computed(() =>
	[...teams.value, ...people.value].filter(
		(s) => !grants.value.some((g) => isSubject(g, s)),
	),
)
const adminCount = computed(
	() => grants.value.filter((g) => g.role === "admin").length,
)
const maintainerCount = computed(
	() => grants.value.filter((g) => holdsMaintainer(g)).length,
)
const sourceName = computed(() => {
	const source = rules.value?.sourceDocumentId
		? extractDocumentTreeElement(
				fetchDocumentTree.data.value ?? [],
				rules.value.sourceDocumentId,
			)
		: null

	return source?.documentName ?? ""
})
const workspace = computed(() => fetchOrganization.data.value?.data)
const openTeams = ref<string[]>([])

// core announces no change of rules, but each one changes the tree. A read
// during a save could undo the save on screen, and the save reads the rules
// itself.
onMounted(() => {
	unsubWsTreeChange = wsState.state?.subscribe(
		WS_DOCUMENT_TREE_CHANGE_TOPIC,
		() => {
			if (updateDocumentAccessRules.asyncStatus.value === "loading") {
				return
			}

			void fetchRules.refetch()
		},
	)
})
onUnmounted(() => {
	unsubWsTreeChange?.()
})

function subjectName(grant: DocumentGrant) {
	return resolve([grant.subject])[0]?.name ?? ""
}

function personName(userId: string) {
	return people.value.find((p) => p.id === userId)?.name ?? ""
}

function isSubject(grant: DocumentGrant, subject: ListedSubject) {
	return grant.subject.type === subject.type && grant.subject.id === subject.id
}

function listedMaintainerIds(grant: DocumentGrant) {
	return grant.options?.maintainerIds ?? []
}

function holdsMaintainer(grant: DocumentGrant) {
	return grant.maintainer || listedMaintainerIds(grant).length > 0
}

function teamUserIds(id: string) {
	return fetchAccessGroups.data.value?.find((g) => g.id === id)?.userIds ?? []
}

function teamPeople(id: string) {
	const ids = teamUserIds(id)

	return people.value.filter((p) => ids.includes(p.id))
}

// a team maintains the document as a whole or lists its maintainers one by one
function isTeamMaintainer(grant: DocumentGrant, userId: string) {
	return grant.maintainer || listedMaintainerIds(grant).includes(userId)
}

function teamMaintainerCount(grant: DocumentGrant) {
	return teamUserIds(grant.subject.id).filter((userId) =>
		isTeamMaintainer(grant, userId),
	).length
}

function toggleTeam(id: string) {
	openTeams.value = openTeams.value.includes(id)
		? openTeams.value.filter((openId) => openId !== id)
		: [...openTeams.value, id]
}

function isLastAdmin(grant: DocumentGrant) {
	return grant.role === "admin" && adminCount.value === 1
}

function isLastMaintainer(grant: DocumentGrant) {
	return holdsMaintainer(grant) && maintainerCount.value === 1
}

function isLastListedMaintainer(grant: DocumentGrant, userId: string) {
	const listed = listedMaintainerIds(grant)

	return isLastMaintainer(grant) && listed.length === 1 && listed[0] === userId
}

// a person in a team that maintains the document as a whole is one already. A
// team of viewers has no maintainers, and the last maintainer stays.
function personMaintainerLocked(grant: DocumentGrant, userId: string) {
	return (
		grant.role === "viewer" ||
		grant.maintainer ||
		isLastListedMaintainer(grant, userId)
	)
}

function personMaintainerTooltip(grant: DocumentGrant, userId: string) {
	if (grant.role === "viewer") {
		return t("access.page.person-maintainer-tooltips.viewer-team")
	}

	if (grant.maintainer) {
		return t("access.page.person-maintainer-tooltips.whole-team")
	}

	if (isLastListedMaintainer(grant, userId)) {
		return t("access.page.keeps-admin-and-maintainer")
	}

	return isTeamMaintainer(grant, userId)
		? t("access.page.person-maintainer-tooltips.remove")
		: t("access.page.person-maintainer-tooltips.add")
}

// the last admin keeps that role, and the last maintainer cannot become a
// viewer, because a viewer is never a maintainer
function roleLocked(grant: DocumentGrant, role: DocumentGrantRole) {
	return (
		(role !== "admin" && isLastAdmin(grant)) ||
		(role === "viewer" && isLastMaintainer(grant))
	)
}

async function addGrant(subject: ListedSubject) {
	await save(
		[
			...grants.value,
			{
				subject: { type: subject.type, id: subject.id },
				role: "editor",
				maintainer: false,
			},
		],
		t("access.page.toasts.granted.editor", { name: subject.name }),
	)
}

async function changeRole(grant: DocumentGrant, role: DocumentGrantRole) {
	await save(
		grants.value.map((g) => {
			if (g !== grant) {
				return g
			}

			if (role === "viewer") {
				return withListedMaintainers(
					{ ...g, role: role, maintainer: false },
					[],
				)
			}

			return { ...g, role: role }
		}),
		t(`access.page.toasts.granted.${role}`, { name: subjectName(grant) }),
	)
}

// a team marked as a whole lists no one, and a team unmarked lists no one
// either
async function changeMaintainer(grant: DocumentGrant, maintainer: boolean) {
	await save(
		grants.value.map((g) =>
			g === grant
				? withListedMaintainers({ ...g, maintainer: maintainer }, [])
				: g,
		),
		!maintainer
			? t("access.page.toasts.maintainer-removed", {
					name: subjectName(grant),
				})
			: grant.subject.type === "group"
				? t("access.page.toasts.team-maintainer-added", {
						name: subjectName(grant),
					})
				: t("access.page.toasts.maintainer-added", {
						name: subjectName(grant),
					}),
	)
}

async function changePersonMaintainer(
	grant: DocumentGrant,
	userId: string,
	maintainer: boolean,
) {
	const listed = listedMaintainerIds(grant).filter((id) => id !== userId)

	await save(
		grants.value.map((g) =>
			g === grant
				? withListedMaintainers(g, maintainer ? [...listed, userId] : listed)
				: g,
		),
		maintainer
			? t("access.page.toasts.maintainer-added", { name: personName(userId) })
			: t("access.page.toasts.maintainer-removed", {
					name: personName(userId),
				}),
	)
}

// only a team's grant carries options, because core refuses them on a
// person's
function withListedMaintainers(
	grant: DocumentGrant,
	maintainerIds: string[],
): DocumentGrant {
	if (grant.subject.type !== "group") {
		return grant
	}

	return { ...grant, options: { maintainerIds: maintainerIds } }
}

async function removeGrant(grant: DocumentGrant) {
	await save(
		grants.value.filter((g) => g !== grant),
		t("access.page.toasts.removed", { name: subjectName(grant) }),
	)
}

async function changeEveryone(role: DocumentEveryoneRole) {
	await save(
		grants.value,
		t(`access.page.toasts.everyone.${role}`, {
			workspace: workspace.value?.name ?? "",
		}),
		role,
	)
}

// the document gets its own copy of the rules it inherits. Without rules to
// copy, the owner starts them as admin and maintainer, because a document needs
// both.
async function customize() {
	if (!unruled.value) {
		await save(grants.value, t("access.page.toasts.customized"))

		return
	}

	const userId = fetchAuthSession.state.value.data?.data?.user.id
	if (!userId) {
		return
	}

	await save(
		[
			{
				subject: { type: "user", id: userId },
				role: "admin",
				maintainer: true,
			},
		],
		t("access.page.toasts.customized"),
	)
}

async function save(
	nextGrants: DocumentGrant[],
	successMessage: string,
	everyone = rules.value?.everyone,
) {
	if (!everyone) {
		return
	}

	try {
		await updateDocumentAccessRules.mutateAsync({
			docId: props.documentId,
			req: { everyone: everyone, grants: nextGrants },
		})
	} catch (err) {
		showRequestErrorToast(
			err,
			t("access.page.errors.update-failed"),
			errorDescription(err),
		)

		return
	}

	showToastMessage("success", successMessage)
}

async function reset() {
	try {
		await resetDocumentAccessRules.mutateAsync({ docId: props.documentId })
	} catch (err) {
		showRequestErrorToast(err, t("access.page.errors.reset-failed"))

		return
	}

	showToastMessage("success", t("access.page.toasts.reset"))
}

function errorDescription(err: unknown) {
	switch ((err as { data?: { code?: unknown } | null }).data?.code) {
		case DOCUMENT_ACCESS_NO_ADMIN_CODE:
		case DOCUMENT_ACCESS_NO_MAINTAINER_CODE:
			return t("access.page.keeps-admin-and-maintainer")
		case DOCUMENT_ACCESS_UNKNOWN_SUBJECT_CODE:
			return t("access.page.errors.unknown-subject")
		case DOCUMENT_ACCESS_UNKNOWN_MAINTAINER_CODE:
			return t("access.page.errors.unknown-maintainer")
		case DOCUMENT_ACCESS_RULES_CHANGED_CODE:
			return t("access.page.errors.rules-changed")
		default:
			return undefined
	}
}
</script>
<template>
	<div class="flex flex-col">
		<div class="flex flex-col gap-0.5 px-3 pt-3 pb-2">
			<h2 class="text-sm font-semibold">{{ $t("access.page.title") }}</h2>
			<p class="text-xs text-muted-foreground">
				{{ $t("access.page.description") }}
			</p>
		</div>
		<template v-if="rules">
			<div
				v-if="!props.topLevel || unruled"
				class="mx-3 mb-2 flex items-center justify-between gap-2 rounded-md bg-muted px-3 py-2 text-xs text-muted-foreground"
			>
				<span class="min-w-0">
					{{
						unruled
							? $t("access.page.no-rules")
							: rules.inherited
								? $t("access.page.inherited", { page: sourceName })
								: $t("access.page.own-rules")
					}}
				</span>
				<ShadcnUiButton
					v-if="rules.canManage"
					type="button"
					variant="ghost-plain"
					size="custom"
					class="shrink-0 p-0 text-xs font-medium text-foreground"
					@click="rules.inherited || unruled ? customize() : reset()"
				>
					{{
						rules.inherited || unruled
							? $t("access.page.customize")
							: $t("access.page.reset")
					}}
				</ShadcnUiButton>
			</div>
			<div v-if="editable" class="px-3 pb-1">
				<AccessSubjectPicker
					:subjects="candidates"
					:placeholder="$t('access.page.search-placeholder')"
					fill
					@select="addGrant"
				/>
			</div>
			<ul v-if="rows.length" class="flex flex-col py-1">
				<li v-for="row in rows" :key="`${row.subject.type}-${row.subject.id}`">
					<div class="flex h-12 items-center gap-2.5 px-3">
						<component
							:is="row.subject.type === 'group' ? 'button' : 'div'"
							:type="row.subject.type === 'group' ? 'button' : undefined"
							:aria-expanded="
								row.subject.type === 'group'
									? openTeams.includes(row.subject.id)
									: undefined
							"
							:aria-label="
								row.subject.type !== 'group'
									? undefined
									: openTeams.includes(row.subject.id)
										? $t('access.page.hide-team-people', {
												name: row.subject.name,
											})
										: $t('access.page.show-team-people', {
												name: row.subject.name,
											})
							"
							:class="
								cn(
									'group/subject flex min-w-0 flex-1 items-center gap-2.5 self-stretch text-left',
									row.subject.type === 'group' && 'cursor-pointer',
								)
							"
							@click="
								row.subject.type === 'group' && toggleTeam(row.subject.id)
							"
						>
							<div class="relative shrink-0">
								<AccessSubjectAvatar
									:subject="row.subject"
									:class="
										row.subject.type === 'group' &&
										'transition-opacity duration-150 group-hover/subject:opacity-30'
									"
								/>
								<Icon
									v-if="row.subject.type === 'group'"
									name="mingcute:right-line"
									:class="
										cn(
											'absolute inset-0 m-auto size-4 text-foreground opacity-0 transition-[opacity,rotate] duration-150 group-hover/subject:opacity-100',
											openTeams.includes(row.subject.id) && 'rotate-90',
										)
									"
								/>
							</div>
							<div class="flex min-w-0 flex-1 flex-col">
								<div class="flex h-5 min-w-0 items-center gap-1">
									<span class="truncate text-2sm font-medium">
										{{ row.subject.name }}
									</span>
									<span
										v-if="
											row.subject.type === 'user'
												? row.grant.maintainer
												: teamMaintainerCount(row.grant) > 0
										"
										class="inline-flex h-4.5 shrink-0 items-center rounded-full border bg-background px-1.5 text-2xs font-medium text-foreground"
									>
										{{
											row.subject.type === "user"
												? $t("access.page.maintainer")
												: $t(
														"access.page.team-maintainers",
														teamMaintainerCount(row.grant),
													)
										}}
									</span>
								</div>
								<span class="truncate text-xs text-muted-foreground">
									{{ row.subject.description }}
								</span>
							</div>
						</component>
						<ShadcnUiDropdownMenu v-if="editable">
							<ShadcnUiDropdownMenuTrigger as-child>
								<ShadcnUiButton
									type="button"
									variant="ghost-plain"
									size="custom"
									class="shrink-0 gap-0.5 text-2sm text-foreground"
								>
									{{ $t(`access.page.roles.${row.grant.role}`) }}
									<Icon
										name="lucide:chevron-down"
										class="size-3.5 translate-y-0.25 text-muted-foreground"
									/>
									<span class="sr-only">
										{{
											$t("access.page.change-role-screen-reader-hint", {
												name: row.subject.name,
											})
										}}
									</span>
								</ShadcnUiButton>
							</ShadcnUiDropdownMenuTrigger>
							<ShadcnUiDropdownMenuContent
								side="bottom"
								align="end"
								class="w-72"
								:inside-sheet="props.insideSheet"
							>
								<ShadcnUiDropdownMenuItem
									v-for="role in GRANT_ROLES"
									:key="role"
									:active="role === row.grant.role"
									:disabled="roleLocked(row.grant, role)"
									@click="changeRole(row.grant, role)"
								>
									<div class="flex min-w-0 flex-1 flex-col gap-0.5">
										<span class="text-2sm text-popover-foreground">
											{{ $t(`access.page.roles.${role}`) }}
										</span>
										<span class="text-xs text-muted-foreground">
											{{ $t(`access.page.grant-role-descriptions.${role}`) }}
										</span>
									</div>
								</ShadcnUiDropdownMenuItem>
								<ShadcnUiDropdownMenuSeparator />
								<div class="flex items-start gap-3 px-2 py-1.25">
									<div class="flex min-w-0 flex-1 flex-col gap-0.5">
										<ShadcnUiLabel
											:for="`maintainer-${row.subject.id}`"
											class="text-2sm font-normal"
										>
											{{ $t("access.page.maintainer") }}
										</ShadcnUiLabel>
										<span class="text-xs text-muted-foreground">
											{{ $t("access.page.maintainer-description") }}
										</span>
									</div>
									<ShadcnUiSwitch
										:id="`maintainer-${row.subject.id}`"
										:model-value="row.grant.maintainer"
										:disabled="
											row.grant.role === 'viewer' ||
											(row.grant.maintainer && isLastMaintainer(row.grant))
										"
										class="mt-0.5"
										@update:model-value="changeMaintainer(row.grant, $event)"
									/>
								</div>
								<ShadcnUiDropdownMenuSeparator />
								<ShadcnUiDropdownMenuItem
									variant="destructive"
									:disabled="
										isLastAdmin(row.grant) || isLastMaintainer(row.grant)
									"
									@click="removeGrant(row.grant)"
								>
									{{ $t("access.page.remove") }}
								</ShadcnUiDropdownMenuItem>
								<template
									v-if="isLastAdmin(row.grant) || isLastMaintainer(row.grant)"
								>
									<ShadcnUiDropdownMenuSeparator />
									<p class="px-2 py-1.25 text-xs text-muted-foreground">
										{{ $t("access.page.keeps-admin-and-maintainer") }}
									</p>
								</template>
							</ShadcnUiDropdownMenuContent>
						</ShadcnUiDropdownMenu>
						<span v-else class="shrink-0 text-2sm">
							{{ $t(`access.page.roles.${row.grant.role}`) }}
						</span>
					</div>
					<ShadcnUiCollapsible
						v-if="row.subject.type === 'group'"
						:open="openTeams.includes(row.subject.id)"
					>
						<ShadcnUiCollapsibleContent
							class="overflow-hidden data-[state=closed]:animate-collapsible-up data-[state=open]:animate-collapsible-down"
						>
							<div class="relative pb-1">
								<span
									aria-hidden="true"
									class="absolute top-0 bottom-2 left-6.5 w-px bg-border"
								/>
								<ul class="flex flex-col">
									<li
										v-for="person in teamPeople(row.subject.id)"
										:key="person.id"
										class="flex h-11 items-center gap-2 pr-3 pl-12.5"
									>
										<AccessSubjectAvatar :subject="person" class="size-6" />
										<div class="flex min-w-0 flex-1 flex-col">
											<span
												class="flex h-5 min-w-0 items-center gap-1 text-2sm"
											>
												<span class="truncate">{{ person.name }}</span>
												<span
													v-if="isTeamMaintainer(row.grant, person.id)"
													class="inline-flex h-4.5 shrink-0 items-center rounded-full border bg-background px-1.5 text-2xs font-medium text-foreground"
												>
													{{ $t("access.page.maintainer") }}
												</span>
											</span>
											<span class="truncate text-xs text-muted-foreground">
												{{ person.description }}
											</span>
										</div>
										<ShadcnUiTooltip v-if="editable" :delay-duration="600">
											<!--
										a disabled switch takes no pointer events, so the
										tooltip listens on a wrapper
									-->
											<ShadcnUiTooltipTrigger as-child>
												<span class="inline-flex shrink-0">
													<ShadcnUiSwitch
														:model-value="
															isTeamMaintainer(row.grant, person.id)
														"
														:disabled="
															personMaintainerLocked(row.grant, person.id)
														"
														:aria-label="
															$t(
																'access.page.person-maintainer-screen-reader-hint',
																{
																	name: person.name,
																},
															)
														"
														class="shrink-0"
														@update:model-value="
															changePersonMaintainer(
																row.grant,
																person.id,
																$event,
															)
														"
													/>
												</span>
											</ShadcnUiTooltipTrigger>
											<ShadcnUiTooltipContent>
												{{ personMaintainerTooltip(row.grant, person.id) }}
											</ShadcnUiTooltipContent>
										</ShadcnUiTooltip>
									</li>
								</ul>
							</div>
						</ShadcnUiCollapsibleContent>
					</ShadcnUiCollapsible>
				</li>
			</ul>
			<div class="mx-3 h-px bg-border" />
			<div class="flex flex-col py-1">
				<div class="flex h-12 items-center gap-2.5 px-3">
					<ShadcnUiAvatar class="size-7 shrink-0 rounded-md">
						<ShadcnUiAvatarImage
							:src="workspace?.logo || ''"
							:alt="$t('access.page.workspace-logo-alt')"
						/>
						<ShadcnUiAvatarFallback class="rounded-md border">
							<LazyDefaultAvatar
								kind="organization"
								:seed="workspace?.id || ''"
								decorative
							/>
						</ShadcnUiAvatarFallback>
					</ShadcnUiAvatar>
					<div class="flex min-w-0 flex-1 flex-col">
						<span class="truncate text-2sm font-medium">
							{{
								$t("access.page.everyone-name", {
									workspace: workspace?.name ?? "",
								})
							}}
						</span>
						<span class="truncate text-xs text-muted-foreground">
							{{ $t("access.page.everyone-description", people.length) }}
						</span>
					</div>
					<ShadcnUiDropdownMenu v-if="editable">
						<ShadcnUiDropdownMenuTrigger as-child>
							<ShadcnUiButton
								type="button"
								variant="ghost-plain"
								size="custom"
								class="shrink-0 gap-0.5 text-2sm text-foreground"
							>
								{{ $t(`access.page.roles.${rules.everyone}`) }}
								<Icon
									name="lucide:chevron-down"
									class="size-3.5 translate-y-0.25 text-muted-foreground"
								/>
							</ShadcnUiButton>
						</ShadcnUiDropdownMenuTrigger>
						<ShadcnUiDropdownMenuContent
							side="bottom"
							align="end"
							class="w-72"
							:inside-sheet="props.insideSheet"
						>
							<ShadcnUiDropdownMenuItem
								v-for="role in EVERYONE_ROLES"
								:key="role"
								:active="role === rules.everyone"
								@click="changeEveryone(role)"
							>
								<div class="flex min-w-0 flex-1 flex-col gap-0.5">
									<span class="text-2sm text-popover-foreground">
										{{ $t(`access.page.roles.${role}`) }}
									</span>
									<span class="text-xs text-muted-foreground">
										{{ $t(`access.page.everyone-role-descriptions.${role}`) }}
									</span>
								</div>
							</ShadcnUiDropdownMenuItem>
						</ShadcnUiDropdownMenuContent>
					</ShadcnUiDropdownMenu>
					<span v-else class="shrink-0 text-2sm">
						{{ $t(`access.page.roles.${rules.everyone}`) }}
					</span>
				</div>
				<div class="flex h-12 items-center gap-2.5 px-3">
					<div
						class="flex size-7 shrink-0 items-center justify-center rounded-full border bg-muted"
					>
						<Icon
							name="mingcute:user-star-line"
							class="size-4 text-muted-foreground"
						/>
					</div>
					<div class="flex min-w-0 flex-1 flex-col">
						<span class="truncate text-2sm font-medium">
							{{ $t("access.page.owners-name") }}
						</span>
						<span class="truncate text-xs text-muted-foreground">
							{{ $t("access.page.owners-description") }}
						</span>
					</div>
					<span class="shrink-0 text-2sm text-muted-foreground">
						{{ $t("access.page.roles.admin") }}
					</span>
				</div>
			</div>
			<p class="border-t px-3 py-2.5 text-xs text-muted-foreground">
				{{
					rules.canManage
						? $t("access.page.footer")
						: $t("access.page.read-only-footer")
				}}
			</p>
		</template>
		<p
			v-else-if="fetchRules.error.value"
			class="px-3 pb-3 text-xs text-muted-foreground"
		>
			{{ $t("access.page.errors.load-failed") }}
		</p>
		<div v-else class="flex h-24 items-center justify-center">
			<Icon
				name="svg-spinners:blocks-shuffle-3"
				class="size-4 text-muted-foreground"
			/>
		</div>
	</div>
</template>
