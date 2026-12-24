import 'package:appstorys_sdk_3_0/appstorys.dart';

const kLogin = 'login';

class ShopEvents {
  static const checkout = 'checkout_started';
  static const String share = 'shared_cart';
}

class Analytics {
  static void log(String name, [Map<String, dynamic>? props]) {
    AppStorys.trackEvents(event: name, metadata: props);
  }

  static void named({required String event, Map<String, dynamic>? data}) {
    AppStorys.trackEvents(event: event, metadata: data);
  }
}

void logEvent(String name) {
  AppStorys.trackEvents(event: name);
}
