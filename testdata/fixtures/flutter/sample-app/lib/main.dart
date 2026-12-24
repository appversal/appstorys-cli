void main() {
  AppStorys.initialize(const String.fromEnvironment('APPSTORYS_APP_ID'), const String.fromEnvironment('APPSTORYS_ACCOUNT_ID'), '');
  runApp(MyApp());
}
