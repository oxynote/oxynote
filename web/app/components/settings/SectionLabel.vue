<template>
	<div class="mb-2 flex items-center justify-between gap-2">
		<h3 class="text-2sm font-medium text-muted-foreground">
			<slot />
		</h3>
		<slot name="action" />
	</div>
</template>
