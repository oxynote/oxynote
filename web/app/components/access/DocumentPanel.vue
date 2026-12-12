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

// the last admin keeps that role, and the last maintainer cannot become a
// viewer, because a viewer is never a maintainer
function roleLocked(grant: DocumentGrant, role: DocumentGrantRole) {
	return (
		(role !== "admin" && isLastAdmin(grant)) ||
		(role === "viewer" && isLastMaintainer(grant))
	)
}

async function addGrant(subject: ListedSubject) {
	await save([
		...grants.value,
		{
			subject: { type: subject.type, id: subject.id },
			role: "editor",
			maintainer: false,
		},
	])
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
	await save(grants.value.filter((g) => g !== grant))
}

async function changeEveryone(role: DocumentEveryoneRole) {
	await save(grants.value, role)
}

// the document gets its own copy of the rules it inherits. Without rules to
// copy, the owner starts them as admin and maintainer, because a document needs
// both.
async function customize() {
	if (!unruled.value) {
		await save(grants.value)

		return
	}

	const userId = fetchAuthSession.state.value.data?.data?.user.id
	if (!userId) {
		return
	}

	await save([
		{ subject: { type: "user", id: userId }, role: "admin", maintainer: true },
	])
}

async function save(
	nextGrants: DocumentGrant[],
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

	showToastMessage("success", t("access.page.updated"))
}

async function reset() {
	try {
		await resetDocumentAccessRules.mutateAsync({ docId: props.documentId })
	} catch (err) {
		showRequestErrorToast(err, t("access.page.errors.reset-failed"))

		return
	}

	showToastMessage("success", t("access.page.updated"))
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
				<span class="min-w-0 truncate">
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
				>
					<button
						type="button"
						class="flex h-8 w-full min-w-0 cursor-pointer items-center gap-1.5 rounded-md border border-input bg-transparent px-3 py-1 text-2sm"
					>
						<span
							class="min-w-0 flex-1 truncate text-left text-muted-foreground"
						>
							{{ $t("access.page.search-placeholder") }}
						</span>
						<Icon name="lucide:chevron-down" class="size-4 shrink-0" />
					</button>
				</AccessSubjectPicker>
			</div>
			<ul v-if="rows.length" class="flex flex-col py-1">
				<li v-for="row in rows" :key="`${row.subject.type}-${row.subject.id}`">
					<div class="flex h-12 items-center gap-2.5 px-3">
						<AccessSubjectAvatar :subject="row.subject" />
						<div class="flex min-w-0 flex-1 flex-col">
							<div class="flex min-w-0 items-center gap-2">
								<div class="flex min-w-0 flex-1 items-center gap-1">
									<span class="truncate text-2sm font-medium">
										{{ row.subject.name }}
									</span>
									<span
										v-if="
											row.subject.type === 'user'
												? row.grant.maintainer
												: teamMaintainerCount(row.grant) > 0
										"
										class="shrink-0 rounded-full bg-muted px-1.75 py-0.5 text-xs font-semibold text-muted-foreground"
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
													{{
														$t(`access.page.grant-role-descriptions.${role}`)
													}}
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
												@update:model-value="
													changeMaintainer(row.grant, $event)
												"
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
										<p
											v-if="
												isLastAdmin(row.grant) || isLastMaintainer(row.grant)
											"
											class="px-2 pt-1 pb-1.25 text-xs text-muted-foreground"
										>
											{{ $t("access.page.keeps-admin-and-maintainer") }}
										</p>
									</ShadcnUiDropdownMenuContent>
								</ShadcnUiDropdownMenu>
								<span v-else class="shrink-0 text-2sm">
									{{ $t(`access.page.roles.${row.grant.role}`) }}
								</span>
							</div>
							<div
								class="flex min-w-0 items-center gap-0.5 text-xs text-muted-foreground"
							>
								<span class="truncate">{{ row.subject.description }}</span>
								<ShadcnUiButton
									v-if="row.subject.type === 'group'"
									type="button"
									variant="ghost-plain"
									size="custom"
									class="shrink-0 p-0"
									:aria-expanded="openTeams.includes(row.subject.id)"
									@click="toggleTeam(row.subject.id)"
								>
									<Icon
										name="lucide:chevron-down"
										:class="
											cn(
												'size-3.5 transition-transform',
												openTeams.includes(row.subject.id) && 'rotate-180',
											)
										"
									/>
									<span class="sr-only">
										{{
											openTeams.includes(row.subject.id)
												? $t("access.page.hide-team-people", {
														name: row.subject.name,
													})
												: $t("access.page.show-team-people", {
														name: row.subject.name,
													})
										}}
									</span>
								</ShadcnUiButton>
							</div>
						</div>
					</div>
					<div
						v-if="
							row.subject.type === 'group' && openTeams.includes(row.subject.id)
						"
						class="relative pb-1"
					>
						<span
							aria-hidden="true"
							class="absolute top-0 bottom-2 left-6.5 w-px bg-border"
						/>
						<ul class="flex flex-col">
							<li
								v-for="person in teamPeople(row.subject.id)"
								:key="person.id"
								class="flex h-8.5 items-center gap-2 pr-3 pl-12.5"
							>
								<AccessSubjectAvatar :subject="person" class="size-5.5" />
								<span class="flex min-w-0 flex-1 items-center gap-1 text-2sm">
									<span class="truncate">{{ person.name }}</span>
									<span
										v-if="isTeamMaintainer(row.grant, person.id)"
										class="shrink-0 rounded-full bg-muted px-1.75 py-0.5 text-xs font-semibold text-muted-foreground"
									>
										{{ $t("access.page.maintainer") }}
									</span>
								</span>
								<ShadcnUiTooltip v-if="editable">
									<!--
										a disabled switch takes no pointer events, so the
										tooltip listens on a wrapper
									-->
									<ShadcnUiTooltipTrigger as-child>
										<span class="inline-flex shrink-0">
											<ShadcnUiSwitch
												:model-value="isTeamMaintainer(row.grant, person.id)"
												:disabled="personMaintainerLocked(row.grant, person.id)"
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
													changePersonMaintainer(row.grant, person.id, $event)
												"
											/>
										</span>
									</ShadcnUiTooltipTrigger>
									<ShadcnUiTooltipContent>
										{{
											isLastListedMaintainer(row.grant, person.id)
												? $t("access.page.keeps-admin-and-maintainer")
												: $t("access.page.person-maintainer-tooltip")
										}}
									</ShadcnUiTooltipContent>
								</ShadcnUiTooltip>
							</li>
						</ul>
					</div>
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
						<div class="flex min-w-0 items-center gap-2">
							<span class="min-w-0 flex-1 truncate text-2sm font-medium">
								{{
									$t("access.page.everyone-name", {
										workspace: workspace?.name ?? "",
									})
								}}
							</span>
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
												{{
													$t(`access.page.everyone-role-descriptions.${role}`)
												}}
											</span>
										</div>
									</ShadcnUiDropdownMenuItem>
								</ShadcnUiDropdownMenuContent>
							</ShadcnUiDropdownMenu>
							<span v-else class="shrink-0 text-2sm">
								{{ $t(`access.page.roles.${rules.everyone}`) }}
							</span>
						</div>
						<span class="truncate text-xs text-muted-foreground">
							{{ $t("access.page.everyone-description", people.length) }}
						</span>
					</div>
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
						<div class="flex min-w-0 items-center gap-2">
							<span class="min-w-0 flex-1 truncate text-2sm font-medium">
								{{ $t("access.page.owners-name") }}
							</span>
							<span class="shrink-0 text-2sm text-muted-foreground">
								{{ $t("access.page.roles.admin") }}
							</span>
						</div>
						<span class="truncate text-xs text-muted-foreground">
							{{ $t("access.page.owners-description") }}
						</span>
					</div>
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
