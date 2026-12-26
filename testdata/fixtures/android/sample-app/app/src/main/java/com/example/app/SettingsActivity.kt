package com.example.app

import com.appversal.appstorys.AppStorys

class SettingsActivity {
    fun onResume() {
        AppStorys.getInstance().getScreenCampaigns("Settings Screen", listOf("widget_settings"))
    }
}

@Composable
fun SettingsScreen() {
    overlayElements()
}
