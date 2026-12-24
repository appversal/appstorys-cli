import 'package:flutter/material.dart';
import 'package:appstorys_sdk_3_0/appstorys.dart';
import 'package:events_app/analytics.dart';

void buy(int count, int total) {
  AppStorys.trackEvents(event: ShopEvents.checkout, metadata: {'total': total, 'items': count});
  AppStorys.trackEvents(event: 'purchase_${count}_items');
  AppStorys.trackEvents(event: 'clicked', metadata: {'button': 'buy'});
  AppStorys.trackEvents(event: 'add_to_cart', metadata: {'price': 42, 'source': 'cart'});
}

void login(String screen) {
  Analytics.log(kLogin, {'method': 'password'});
  Analytics.log('add_to_cart', {'price': '42', 'source': 'login'});
  Analytics.named(event: ShopEvents.share, data: {'via': 'link'});
  logEvent('logout');
  Analytics.log(screen);
}
